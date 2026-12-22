package sdk

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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
	verb spec.CheckVerbProvider
}

// NewCheckRow returns the check-row server half for one verb.
func NewCheckRow(verb spec.CheckVerbProvider) *CheckRow {
	return &CheckRow{verb: verb}
}

// Check answers the `check` row: it validates the call header and the #CheckInput envelope, builds
// the context from the input, runs the verb's one observation (D-ROLE-5) and returns its
// #CheckOutput JSON. The step's input is what `config` holds under the verb's word (D-VERB-9). A decode
// or key error, any other key in `config` among them, is a #Error reply with code `invalid`.
func (r *CheckRow) Check(ctx context.Context, in *pb.CheckInput) (*pb.CheckOutput, error) {
	if len(in.GetHeaderJson()) == 0 {
		return checkRowError("", "invalid", "check: missing call header (D-PROTO-6)"), nil
	}
	var header spec.CallHeader
	if err := json.Unmarshal(in.GetHeaderJson(), &header); err != nil {
		return checkRowError("", "invalid", "check header: "+err.Error()), nil
	}
	callID := string(header.CallID)
	if string(header.Key) == "" {
		return checkRowError(callID, "invalid", "check: call header carries no key (D-ROLE-2)"), nil
	}
	if want := "verb:" + r.verb.Reserved(); string(header.Key) != want {
		return checkRowError(callID, "invalid", fmt.Sprintf("check key %q is not the verb %q this server answers", header.Key, r.verb.Reserved())), nil
	}
	ctx = ContextWithCallHeader(ctx, in.GetHeaderJson())
	check, err := climodel.DecodeCheckInputJSON(in.GetCheck())
	if err != nil {
		return checkRowError(callID, "invalid", "check input: "+err.Error()), nil
	}
	input, ok := check.Config[r.verb.Reserved()]
	if !ok || len(check.Config) != 1 {
		return checkRowError(callID, "invalid", fmt.Sprintf("check input: config holds %q, want the word of the verb %q alone (D-VERB-9)", slices.Sorted(maps.Keys(check.Config)), r.verb.Reserved())), nil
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
		return checkRowError(callID, errorCode(err), status.Convert(err).Message()), nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return checkRowError(callID, "internal", "encode check output: "+err.Error()), nil
	}
	return &pb.CheckOutput{Check: raw, CallId: callID}, nil
}

// errorCode is the `_errorCode` word of a call that did not do its work (D-PROTO-7, D-PROTO-8).
func errorCode(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), status.Code(err) == codes.DeadlineExceeded:
		return "deadline"
	case errors.Is(err, context.Canceled), status.Code(err) == codes.Canceled:
		return "cancelled"
	case status.Code(err) == codes.PermissionDenied:
		return "denied"
	case status.Code(err) == codes.InvalidArgument:
		return "invalid"
	}
	return "unavailable"
}

func checkRowError(callID, code, message string) *pb.CheckOutput {
	raw, _ := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{code, message})
	return &pb.CheckOutput{ErrorJson: raw, CallId: callID}
}

// checkContext is the CheckContext a verb gets, built from a validated #CheckInput: the resolved
// context scalars, endpoints and display (D-VERB-9). What only core can do, running a command in the
// check's venue, reaching one of its ports and reading a secret, it asks core for (D-VENUE-5).
//
// It keeps the first access the check did not get. Such a check observed nothing, so Check answers with
// that error and never with what the verb made of it, which could match what the check expects.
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

// served records err, the outcome of asking for an access, and returns it.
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
	return ExecutorFromHost("")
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
		return spec.CheckGraphicsEndpoint{}, fmt.Errorf("venue %s does not serve display (serves %v)", arm, accesses)
	}
	raw, ok := c.in.Venue["display"]
	if !ok {
		return spec.CheckGraphicsEndpoint{}, fmt.Errorf("venue %s serves display but carries no display endpoint", arm)
	}
	disp, ok := raw.(map[string]any)
	if !ok {
		return spec.CheckGraphicsEndpoint{}, fmt.Errorf("venue %s: display is %T, not an object", arm, raw)
	}
	var out spec.CheckGraphicsEndpoint
	if addr, _ := disp["address"].(string); addr != "" {
		out.Addr = addr
	} else if sock, _ := disp["socket"].(string); sock != "" {
		out.Socket = sock
	} else {
		return spec.CheckGraphicsEndpoint{}, fmt.Errorf("venue %s: display carries neither address nor socket", arm)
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
	raw, err := base64.StdEncoding.DecodeString(string(val.Secret))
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
		return "", nil, fmt.Errorf("venue output: want exactly one venue arm, found %v", found)
	}
	return found[0], v[found[0]], nil
}

func venueAccesses(v spec.VenueOutput, arm string) ([]string, error) {
	raw, ok := v["access"]
	if !ok {
		return nil, fmt.Errorf("venue %s: no access list", arm)
	}
	switch list := raw.(type) {
	case []string:
		return list, nil
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("venue %s: access entry %v is %T, not a word", arm, item, item)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("venue %s: access is %T, not a list", arm, raw)
	}
}
