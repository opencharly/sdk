package sdk

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	spechttp "github.com/opencharly/spec/http"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// CheckRow serves the method table's `check` row for a fetched (out-of-process) verb plugin
// (D-ROLE-1, D-ROLE-2, D-PROTO-1, D-PROTO-3). A verb plugin embeds *CheckRow beside *Meta in its
// CharlyServer and constructs it with its CheckVerbProvider; Check decodes the validated
// #CheckInput envelope, builds the CheckContext from the input's resolved context (D-VERB-9) and
// venue accesses (D-VENUE-5), and runs the same RunVerb the compiled-in placement calls.
type CheckRow struct {
	verb   spec.CheckVerbProvider
	schema func() (*SchemaValidator, error)
}

// NewCheckRow returns the check-row server half for one verb. dir is where schema, the CUE module the plugin
// embeds, has its package, whose definition for the word each input is held to (D-SCH-10).
func NewCheckRow(verb spec.CheckVerbProvider, schema fs.FS, dir string) *CheckRow {
	return &CheckRow{verb, composedOnce(schema, dir)}
}

// NewVerbRow is the check-row server half for the verb word whose input is a T, the type its plugin
// generates from its schema (D-SCH-10). observe makes the one observation. Its error means that nothing
// was observed: the call then ends with it, and the check never has a result.
func NewVerbRow[T any](schema fs.FS, dir, word string, observe func(context.Context, *VerbCheck, T) (spec.CheckOutput, error)) *CheckRow {
	return NewCheckRow(typedVerb[T]{word, observe}, schema, dir)
}

// NewVerbServer is the whole CharlyServer of a plugin that serves only this verb: the module and the method
// of its reply to `describe`, and the check row of NewVerbRow.
func NewVerbServer[T any](module spec.Module, schema fs.FS, dir, word string, observe func(context.Context, *VerbCheck, T) (spec.CheckOutput, error)) pb.CharlyServer {
	d := spec.DescribeOutput{Module: module}
	d.Method.Verb = map[string][]spec.Word{word: {"check"}}
	return struct {
		*Meta
		*CheckRow
	}{NewMeta(d), NewVerbRow(schema, dir, word, observe)}
}

type typedVerb[T any] struct {
	word    string
	observe func(context.Context, *VerbCheck, T) (spec.CheckOutput, error)
}

func (v typedVerb[T]) Reserved() string { return v.word }

func (v typedVerb[T]) RunVerb(ctx context.Context, cc spec.CheckContext, step *spec.Step) spec.CheckOutput {
	c := cc.(*checkContext)
	var in T
	raw, err := json.Marshal(step.Input)
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil {
		_ = c.served(callerror.Errorf("invalid", "the input of %s: %s", v.word, err))
		return spec.CheckOutput{}
	}
	out, err := v.observe(ctx, &VerbCheck{c}, in)
	_ = c.served(err)
	return out
}

// VerbCheck is what core resolved for the check a verb serves (D-VERB-9), and the way to the venue it
// runs in. A request that core refuses ends the check with that error, whatever the verb makes of it.
type VerbCheck struct{ c *checkContext }

// Run runs a shell script in the venue, as the user the check names.
func (v *VerbCheck) Run(ctx context.Context, script string) (stdout, stderr string, exit int, err error) {
	return v.c.Exec().RunCapture(ctx, script)
}

// Forward asks for a TCP port of the venue, on its loopback or on the host the venue knows by that name,
// and returns the address this process reaches it at until the check ends (D-VENUE-5).
func (v *VerbCheck) Forward(ctx context.Context, on spec.Hostname, port spec.Port) (string, error) {
	h, err := host(ctx)
	if err != nil {
		return "", v.c.served(err)
	}
	addr, err := h.Forward(ctx, on, port)
	return string(addr), v.c.served(err)
}

// Endpoint is the endpoint of this name that the check's stack provides, as it is reached where the
// check runs (D-CAP-8).
func (v *VerbCheck) Endpoint(name spec.Name) (spec.ResolvedEndpoint, error) {
	ep, ok := v.c.in.Endpoint[string(name)]
	if !ok {
		return ep, v.c.served(callerror.Errorf("invalid", "no endpoint %q is provided where the check runs", name))
	}
	return ep, nil
}

// OS holds the words of the operating system the check runs in, the most specific first: what the keys of a
// `package_map` are compared with (D-VERB-9). It is empty where core knows no operating system.
func (v *VerbCheck) OS() []spec.Name { return v.c.in.Os }

// DialTimeout is how long one connection to a port may take.
func (v *VerbCheck) DialTimeout() time.Duration { return v.c.DialTimeout() }

// Check answers the `check` row: it validates the call header and the #CheckInput envelope, builds
// the context from the input, runs the verb's one observation (D-ROLE-5) and returns its
// #CheckOutput JSON. The step's input is what `config` holds under the verb's word (D-VERB-9), held to the
// verb's own definition (D-PROTO-6). A decode or key error, any other key in `config` among them, ends the
// call with the code `invalid`.
func (r *CheckRow) Check(ctx context.Context, in *pb.CheckInput) (*pb.CheckOutput, error) {
	var header spec.CallHeader
	if err := climodel.DecodeReceivedJSON("#CallHeader", in.GetHeaderJson(), &header); err != nil {
		return nil, callerror.Errorf("invalid", "check: %s", err)
	}
	callID := string(header.CallID)
	if want := "verb:" + r.verb.Reserved(); string(header.Key) != want {
		return nil, callerror.Errorf("invalid", "check key %q is not the verb %q this server answers", header.Key, r.verb.Reserved())
	}
	ctx = ContextWithCallHeader(ctx, in.GetHeaderJson())
	check, err := climodel.DecodeCheckInputJSON(in.GetCheck())
	if err != nil {
		return nil, callerror.Errorf("invalid", "check input: %s", err)
	}
	var written struct {
		Config map[string]json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(in.GetCheck(), &written); err != nil {
		return nil, callerror.Errorf("invalid", "check input: %s", err)
	}
	raw, ok := written.Config[r.verb.Reserved()]
	if !ok || len(check.Config) != 1 {
		return nil, callerror.Errorf("invalid", "check input: config holds %q, want the word of the verb %q alone (D-VERB-9)", slices.Sorted(maps.Keys(check.Config)), r.verb.Reserved())
	}
	schema, err := r.schema()
	if err != nil {
		return nil, callerror.Errorf("internal", "%s", err)
	}
	var input any
	if err := schema.receive(definitionOf(r.verb.Reserved())+"Check", raw, &input); err != nil {
		return nil, callerror.Errorf("invalid", "check input: %s", err)
	}
	step := &spec.Step{
		Verb:  r.verb.Reserved(),
		Input: input,
		Phase: check.Phase,
		RunAs: string(check.Run_as),
	}
	cc := newCheckContext(check)
	out := r.verb.RunVerb(ctx, cc, step)
	if err := cmp.Or(ctx.Err(), cc.unserved()); err != nil {
		return nil, callerror.Answer(err)
	}
	answer, err := json.Marshal(out)
	if err != nil {
		return nil, callerror.Errorf("internal", "encode check output: %s", err)
	}
	return &pb.CheckOutput{Check: answer, CallId: callID}, nil
}

// checkContext is the CheckContext a verb gets, built from a validated #CheckInput: the resolved
// context scalars, endpoints and display (D-VERB-9). What only core can do, running a command in the
// check's venue, reaching one of its ports and reading a secret, it asks core for (D-VENUE-5).
//
// It keeps the first reason why the check observed nothing, such as an access it did not get. Check
// answers with that error and never with what the verb made of it, which could match what the check
// expects.
type checkContext struct {
	in spec.CheckInput

	mu   sync.Mutex
	fail error
}

func newCheckContext(in spec.CheckInput) *checkContext { return &checkContext{in: in} }

func (c *checkContext) unserved() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fail
}

// served records err, which is nil when the check got what it asked for, and returns it.
func (c *checkContext) served(err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail == nil {
		c.fail = err
	}
	return err
}

// host is the handle to core's rows for the check being served: the executor its call context
// carries for a built-in verb, else the process's one host client. It names no identity, because a
// check asks for the venue core resolved for it.
func host(ctx context.Context) (*Executor, error) {
	if e, ok := ExecutorFromContext(ctx); ok {
		return NewInProcExecutor(e.client, ""), nil
	}
	e, err := ExecutorFromHost("")
	if err != nil {
		return nil, callerror.Errorf("unavailable", "%s", err)
	}
	return e, nil
}

// venueExecutor runs a verb's commands in the check's venue as the check's `run_as`.
type venueExecutor struct{ c *checkContext }

func (v venueExecutor) RunCapture(ctx context.Context, script string) (stdout, stderr string, exit int, err error) {
	h, err := host(ctx)
	if err == nil {
		stdout, stderr, exit, err = h.RunCaptureAs(ctx, script, v.c.in.Run_as)
	}
	return stdout, stderr, exit, v.c.served(err)
}

func (venueExecutor) Kind() string { return "" }

func (c *checkContext) Exec() spec.CheckExecutor { return venueExecutor{c} }

func (c *checkContext) Mode() spec.CheckRunMode {
	if c.in.Phase == "artifact" {
		return spec.CheckModeBox
	}
	return spec.CheckModeLive
}

func (c *checkContext) HTTPDo(ctx context.Context, req spec.CheckHTTPRequest) (spec.CheckHTTPResponse, error) {
	return spechttp.DoHTTPRequest(ctx, nil, req)
}

func (c *checkContext) DialTimeout() time.Duration {
	if c.in.Dial_timeout == "" {
		return 3 * time.Second
	}
	d, err := time.ParseDuration(c.in.Dial_timeout)
	if err != nil || d <= 0 {
		return 3 * time.Second
	}
	return d
}

func (c *checkContext) Distros() []string {
	out := make([]string, 0, len(c.in.Os))
	for _, w := range c.in.Os {
		out = append(out, string(w))
	}
	return out
}

// ResolveEndpoint asks core for a port of the check's venue, on the host its stack's endpoint names
// for it, else on the loopback.
func (c *checkContext) ResolveEndpoint(ctx context.Context, port int) (string, error) {
	var on spec.Hostname
	for _, ep := range c.in.Endpoint {
		if int(ep.Port) == port {
			on = ep.Host
		}
	}
	h, err := host(ctx)
	if err != nil {
		return "", c.served(err)
	}
	addr, err := h.Forward(ctx, on, spec.Port(port))
	return string(addr), c.served(err)
}

func (c *checkContext) ResolveGraphicsEndpoint(ctx context.Context, _ string) (spec.CheckGraphicsEndpoint, error) {
	ep, err := c.display(ctx)
	return ep, c.served(err)
}

func (c *checkContext) display(ctx context.Context) (spec.CheckGraphicsEndpoint, error) {
	arm, _, err := venueArm(c.in.Venue)
	if err != nil {
		return spec.CheckGraphicsEndpoint{}, err
	}
	accesses, err := venueAccesses(c.in.Venue, arm)
	if err != nil {
		return spec.CheckGraphicsEndpoint{}, err
	}
	if !slices.Contains(accesses, "display") {
		return spec.CheckGraphicsEndpoint{}, callerror.Errorf("invalid", "venue %s does not serve display (serves %v)", arm, accesses)
	}
	raw, ok := c.in.Venue["display"]
	if !ok {
		return spec.CheckGraphicsEndpoint{}, callerror.Errorf("invalid", "venue %s serves display but carries no display endpoint", arm)
	}
	disp, ok := raw.(map[string]any)
	if !ok {
		return spec.CheckGraphicsEndpoint{}, callerror.Errorf("invalid", "venue %s: display is %T, not an object", arm, raw)
	}
	var out spec.CheckGraphicsEndpoint
	if addr, _ := disp["address"].(string); addr != "" {
		out.Addr = addr
	} else if sock, _ := disp["socket"].(string); sock != "" {
		out.Socket = sock
	} else {
		return spec.CheckGraphicsEndpoint{}, callerror.Errorf("invalid", "venue %s: display carries neither address nor socket", arm)
	}
	if secretName, _ := disp["secret"].(string); secretName != "" {
		pw, err := c.secret(ctx, secretName)
		if err != nil {
			return spec.CheckGraphicsEndpoint{}, fmt.Errorf("venue %s display secret %q: %w", arm, secretName, err)
		}
		out.Password = pw
	}
	return out, nil
}

func (c *checkContext) secret(ctx context.Context, name string) (string, error) {
	h, err := host(ctx)
	if err != nil {
		return "", err
	}
	val, err := h.Get(ctx, spec.StoreKeyWire{Secret: spec.Name(name)})
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(string(*val.Secret))
	if err != nil {
		return "", fmt.Errorf("decode secret value: %w", err)
	}
	return string(raw), nil
}

func (c *checkContext) ResolveImageLabel(ctx context.Context, label string) (string, error) {
	return "", errors.New("sdk: ResolveImageLabel is retired by DESIGN D-VENUE-5/D-VERB-8: a protocol verb reaches the provided endpoint by its name through #CheckInput's endpoint map")
}

func (c *checkContext) Box() string      { return "" }
func (c *checkContext) Instance() string { return "" }

func (c *checkContext) AddBackground(pid int) {}

func (c *checkContext) InvokeProvider(ctx context.Context, class, word, op string, paramsJSON, env []byte) ([]byte, error) {
	return nil, errors.New("sdk: InvokeProvider is retired by DESIGN D-VERB-6: a plugin's internal operation is an api method called through the host call row")
}

var venueArms = []string{"container", "ssh", "shell", "kvm", "kube", "script"}

func venueArm(v spec.VenueOutput) (string, any, error) {
	var found []string
	for _, arm := range venueArms {
		if _, ok := v[arm]; ok {
			found = append(found, arm)
		}
	}
	if len(found) != 1 {
		return "", nil, callerror.Errorf("invalid", "venue output: want exactly one venue arm, found %v", found)
	}
	return found[0], v[found[0]], nil
}

func venueAccesses(v spec.VenueOutput, arm string) ([]string, error) {
	raw, ok := v["access"]
	if !ok {
		return nil, callerror.Errorf("invalid", "venue %s: no access list", arm)
	}
	switch list := raw.(type) {
	case []string:
		return list, nil
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, callerror.Errorf("invalid", "venue %s: access entry %v is %T, not a word", arm, item, item)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, callerror.Errorf("invalid", "venue %s: access is %T, not a list", arm, raw)
	}
}
