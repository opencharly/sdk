package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/opencharly/spec/checkhost"
	"github.com/opencharly/spec/climodel"
	specexec "github.com/opencharly/spec/exec"
	spechttp "github.com/opencharly/spec/http"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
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
// #CheckOutput JSON. A decode or key error is a #Error reply with code `invalid`.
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
	cc := newCheckContext(ctx, check)
	defer cc.close()
	step := &spec.Step{
		Verb:  r.verb.Reserved(),
		Input: map[string]any(check.Config),
		Phase: check.Phase,
		RunAs: string(check.Run_as),
	}
	out := r.verb.RunVerb(ctx, cc, step)
	raw, err := json.Marshal(out)
	if err != nil {
		return checkRowError(callID, "internal", "encode check output: "+err.Error()), nil
	}
	return &pb.CheckOutput{Check: raw, CallId: callID}, nil
}

func checkRowError(callID, code, message string) *pb.CheckOutput {
	raw, _ := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{code, message})
	return &pb.CheckOutput{ErrorJson: raw, CallId: callID}
}

// checkContext is the plugin-side CheckContext built from a validated #CheckInput: the venue
// executor for Exec (D-VENUE-5), the resolved context scalars (D-VERB-9), the stack's resolved
// endpoints, the display endpoint and the host service for a display secret.
type checkContext struct {
	in       spec.CheckInput
	executor spec.CheckExecutor
	opened   []*checkhost.CheckEndpoint
	host     *Executor
	conn     io.Closer
}

func newCheckContext(ctx context.Context, in spec.CheckInput) *checkContext {
	c := &checkContext{in: in}
	ex, err := specexec.VenueFromOutput(in.Venue)
	if err != nil {
		c.executor = failingExecutor{err: err}
	} else {
		c.executor = ex
	}
	if e, ok := ExecutorFromContext(ctx); ok {
		c.host = e
	} else if client, conn, herr := transport.HostClient(); herr == nil {
		c.host = NewInProcExecutor(client, "")
		c.conn = conn
	}
	return c
}

func (c *checkContext) close() {
	for _, ep := range c.opened {
		ep.Close()
	}
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

// failingExecutor carries the venue refusal to the verb's first Exec call (D-VENUE-2): Exec has
// no error return, so the RunCapture error names the venue and the lacking access.
type failingExecutor struct{ err error }

func (f failingExecutor) RunCapture(context.Context, string) (string, string, int, error) {
	return "", "", 0, f.err
}

func (f failingExecutor) Kind() string { return "" }

func (c *checkContext) Exec() spec.CheckExecutor { return c.executor }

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

func (c *checkContext) ResolveEndpoint(ctx context.Context, port int) (string, error) {
	for _, ep := range c.in.Endpoint {
		if int(ep.Port) == port && ep.Host != "" {
			return fmt.Sprintf("%s:%d", ep.Host, ep.Port), nil
		}
	}
	arm, fields, err := venueArm(c.in.Venue)
	if err != nil {
		return "", err
	}
	accesses, err := venueAccesses(c.in.Venue, arm)
	if err != nil {
		return "", err
	}
	if !slices.Contains(accesses, "forward") {
		return "", fmt.Errorf("venue %s does not serve forward (serves %v)", arm, accesses)
	}
	if via, ok := c.in.Venue["via"]; ok && via != nil {
		return "", fmt.Errorf("venue %s: forward is resolved for a single-hop venue and no provided endpoint matches port %d", arm, port)
	}
	desc, err := venueForwardDescriptor(arm, fields)
	if err != nil {
		return "", err
	}
	ep, err := openForward(desc, port)
	if err != nil {
		return "", err
	}
	c.opened = append(c.opened, ep)
	return ep.Addr, nil
}

func (c *checkContext) ResolveGraphicsEndpoint(ctx context.Context, kind string) (spec.CheckGraphicsEndpoint, error) {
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
	if c.host == nil {
		return "", errors.New("no host service to read the secret")
	}
	val, err := c.host.Get(ctx, spec.StoreKeyWire{Secret: spec.Name(name)})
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

// openForward resolves an in-venue port through checkhost; a package variable so a test can
// drive the venue-to-descriptor construction without an engine or an ssh process.
var openForward = checkhost.EndpointForVenue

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

func venueForwardDescriptor(arm string, fields any) (spec.VenueDescriptor, error) {
	obj, ok := fields.(map[string]any)
	if !ok {
		return spec.VenueDescriptor{}, fmt.Errorf("venue %s: arm is %T, not an object", arm, fields)
	}
	switch arm {
	case "shell":
		return spec.VenueDescriptor{Kind: "shell"}, nil
	case "container":
		driver, _ := obj["driver"].(string)
		name, _ := obj["name"].(string)
		if driver == "" || name == "" {
			return spec.VenueDescriptor{}, fmt.Errorf("venue container: driver or name is missing")
		}
		return spec.VenueDescriptor{Kind: "container", Engine: driver, ContainerName: name}, nil
	case "ssh":
		host, _ := obj["host"].(string)
		if host == "" {
			return spec.VenueDescriptor{}, fmt.Errorf("venue ssh: host is missing")
		}
		port := 22
		if p, ok := obj["port"]; ok {
			n, err := venueInt(p)
			if err != nil {
				return spec.VenueDescriptor{}, fmt.Errorf("venue ssh: port: %w", err)
			}
			port = n
		}
		user, _ := obj["user"].(string)
		args, err := sshOptionArgs(obj["option"])
		if err != nil {
			return spec.VenueDescriptor{}, err
		}
		return spec.VenueDescriptor{Kind: "ssh", Host: host, Port: port, User: user, Args: args}, nil
	default:
		return spec.VenueDescriptor{}, fmt.Errorf("venue %s: forward is not defined for this arm", arm)
	}
}

func sshOptionArgs(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	opts := map[string]string{}
	switch m := raw.(type) {
	case map[string]any:
		for k, v := range m {
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("venue ssh: option %q is %T, not text", k, v)
			}
			opts[k] = s
		}
	case map[string]string:
		maps.Copy(opts, m)
	default:
		return nil, fmt.Errorf("venue ssh: option is %T, not a map", raw)
	}
	if len(opts) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(opts))
	for k := range opts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	args := make([]string, 0, len(keys)*2)
	for _, k := range keys {
		args = append(args, "-o", k+"="+opts[k])
	}
	return args, nil
}

func venueInt(raw any) (int, error) {
	switch n := raw.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case int32:
		return int(n), nil
	case uint64:
		return int(n), nil
	case float64:
		if n != float64(int(n)) {
			return 0, fmt.Errorf("not an integer: %v", n)
		}
		return int(n), nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, err
		}
		return int(i), nil
	default:
		return 0, fmt.Errorf("not a number: %T", raw)
	}
}
