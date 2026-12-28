package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

type probeVerb struct {
	run func(context.Context, spec.CheckContext, *spec.Step) spec.CheckOutput
}

func (probeVerb) Reserved() string { return "probe" }

func (p probeVerb) RunVerb(ctx context.Context, cc spec.CheckContext, step *spec.Step) spec.CheckOutput {
	return p.run(ctx, cc, step)
}

// probeSchema takes any input of the verb probe.
var probeSchema = fstest.MapFS{"schema/probe.cue": {Data: []byte("package schema\n\n#ProbeCheck: _\n")}}

func probeRow(verb probeVerb) *CheckRow { return NewCheckRow(verb, probeSchema, "schema") }

// callID is the id of each call of these tests.
var callID = strings.Repeat("1", 32)

func probeHeader(t *testing.T, key string) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"call_id": callID, "key": key, "project": "sha256:" + strings.Repeat("a", 64), "deadline": "60s",
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// checkErrorCode is the code and the message of the #Error a check ended with.
func checkErrorCode(t *testing.T, out *pb.CheckOutput, err error) (string, string) {
	t.Helper()
	var e *callerror.Error
	if out != nil || !errors.As(callerror.Received(err, nil), &e) {
		t.Fatalf("the check ended with %v and the reply %v, want an #Error alone", err, out)
	}
	return e.Said.Code, string(e.Said.Message)
}

func TestCheckRowRunsVerbFromCheckInput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "pong")
	}))
	defer srv.Close()

	var gotMode spec.CheckRunMode
	var gotDistros []string
	var gotDial time.Duration
	var gotExec string
	var gotEndpoint string
	verb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, step *spec.Step) spec.CheckOutput {
		if input, ok := step.Input.(map[string]any); !ok || len(input) != 1 || fmt.Sprint(input["port"]) != "22" {
			t.Errorf("the verb got the input %#v, want what the check writes for it", step.Input)
		}
		if step.Verb != "probe" || step.Phase != "deployment" || step.RunAs != "arch" {
			t.Errorf("step = %+v", step)
		}
		gotMode = cc.Mode()
		gotDistros = cc.Distros()
		gotDial = cc.DialTimeout()
		out, stderr, exit, err := cc.Exec().RunCapture(ctx, "echo hello")
		if err != nil || exit != 0 || stderr != "" || !strings.Contains(out, "hello") {
			t.Errorf("Exec = %q, %q, %d, %v", out, stderr, exit, err)
		}
		gotExec = out
		addr, err := cc.ResolveEndpoint(ctx, 8080)
		if err != nil {
			t.Errorf("ResolveEndpoint: %v", err)
		}
		gotEndpoint = addr
		if addr, err := cc.ResolveEndpoint(ctx, 9222); err != nil || addr != "127.0.0.1:41236" {
			t.Errorf("an undeclared port = %q, %v", addr, err)
		}
		resp, err := cc.HTTPDo(ctx, spec.CheckHTTPRequest{Method: "GET", URL: srv.URL})
		if err != nil || resp.Status != 200 || string(resp.Body) != "pong" {
			t.Errorf("HTTPDo = %+v, %v", resp, err)
		}
		return spec.CheckOutput{Stdout: "observed", ExitStatus: 0}
	}}
	h := &venueHost{forward: map[string]string{"10.0.0.4:8080": "127.0.0.1:41235", "127.0.0.1:9222": "127.0.0.1:41236"}}
	row := probeRow(verb)
	wire := `{"config":{"probe":{"port":22}},"venue":{"shell":{},"access":["exec","forward"]},"run_as":"arch","phase":"deployment","os":["fedora-43","fedora"],"dial_timeout":"5s","endpoint":{"page":{"host":"10.0.0.4","port":8080,"transport":"tcp","protocol":"http","path":"/"}}}`
	out, err := row.Check(hostContext(t, h), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.GetErrorJson()) != 0 {
		t.Fatalf("#Error reply: %s", out.GetErrorJson())
	}
	if out.GetCallId() != callID {
		t.Errorf("CallId = %q, want %s", out.GetCallId(), callID)
	}
	var verdict spec.CheckOutput
	if err := json.Unmarshal(out.GetCheck(), &verdict); err != nil {
		t.Fatal(err)
	}
	if verdict.Stdout != "observed" || verdict.ExitStatus != 0 {
		t.Errorf("verdict = %+v", verdict)
	}
	if gotMode != spec.CheckModeLive || len(gotDistros) != 2 || gotDistros[0] != "fedora-43" || gotDial != 5*time.Second {
		t.Errorf("context = mode %v distros %v dial %v", gotMode, gotDistros, gotDial)
	}
	if !strings.Contains(gotExec, "hello") || gotEndpoint != "127.0.0.1:41235" {
		t.Errorf("exec %q endpoint %q", gotExec, gotEndpoint)
	}
	want := []string{
		`exec {"command":["sh","-c","echo hello"],"run_as":"arch"}`,
		`forward {"host":"10.0.0.4","port":8080}`,
		`forward {"host":"127.0.0.1","port":9222}`,
	}
	if got := h.asked(); !slices.Equal(got, want) {
		t.Errorf("the verb asked core %q, want %q", got, want)
	}
}

func TestCheckRowModeFollowsPhase(t *testing.T) {
	verb := probeVerb{run: func(_ context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		if cc.Mode() != spec.CheckModeBox {
			t.Errorf("Mode = %v, want box for phase artifact", cc.Mode())
		}
		return spec.CheckOutput{}
	}}
	wire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["exec"]},"phase":"artifact"}`
	out, err := probeRow(verb).Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
	}
}

func TestCheckRowRefusesInvalidInput(t *testing.T) {
	row := probeRow(probeVerb{run: func(context.Context, spec.CheckContext, *spec.Step) spec.CheckOutput {
		t.Fatal("RunVerb must not run for an invalid input")
		return spec.CheckOutput{}
	}})
	cases := []struct {
		name, wire, wantMsg string
	}{
		{"missing_phase", `{"config":{"probe":{}},"venue":{"shell":{},"access":["exec"]}}`, "phase"},
		{"fractional_port", `{"config":{"probe":{}},"venue":{"ssh":{"host":"fixture.invalid","port":22.5},"access":["exec"]},"phase":"deployment"}`, "venue"},
		{"another_verb", `{"config":{"other":{}},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`, `["other"]`},
		{"its_word_and_another", `{"config":{"probe":{},"other":{}},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`, "config"},
		{"no_word", `{"config":{},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`, "config"},
		{"not_json", `{`, "no valid JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := row.Check(context.Background(), &pb.CheckInput{Check: []byte(tc.wire), HeaderJson: probeHeader(t, "verb:probe")})
			code, msg := checkErrorCode(t, out, err)
			if code != "invalid" || !strings.Contains(msg, tc.wantMsg) {
				t.Fatalf("error = %s %q, want invalid containing %q", code, msg, tc.wantMsg)
			}
		})
	}
}

// A verb's input is any value its schema describes, so a text arrives as a text.
func TestCheckRowHandsOverATextInput(t *testing.T) {
	var got any
	row := probeRow(probeVerb{run: func(_ context.Context, _ spec.CheckContext, step *spec.Step) spec.CheckOutput {
		got = step.Input
		return spec.CheckOutput{}
	}})
	wire := `{"config":{"probe":"echo hi"},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	out, err := row.Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 || got != "echo hi" {
		t.Fatalf("err=%v reply=%s input=%#v, want the text", err, out.GetErrorJson(), got)
	}
}

func TestCheckRowRefusesWrongKey(t *testing.T) {
	row := probeRow(probeVerb{run: func(context.Context, spec.CheckContext, *spec.Step) spec.CheckOutput {
		t.Fatal("RunVerb must not run for another key")
		return spec.CheckOutput{}
	}})
	wire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	out, err := row.Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:other")})
	code, msg := checkErrorCode(t, out, err)
	if code != "invalid" || !strings.Contains(msg, "verb:other") {
		t.Fatalf("error = %s %q", code, msg)
	}
}

// A venue that does not list `display` refuses it: that is no failure to reach core.
func TestAVenueWithoutADisplayIsInvalid(t *testing.T) {
	blind := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		_, _ = cc.ResolveGraphicsEndpoint(ctx, "vnc")
		return spec.CheckOutput{Stdout: "ok"}
	}}
	wire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["copy"]},"phase":"deployment"}`
	out, err := probeRow(blind).Check(hostContext(t, &venueHost{}), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if code, msg := checkErrorCode(t, out, err); code != "invalid" || !strings.Contains(msg, "venue shell does not serve display") {
		t.Fatalf("error = %s %q, want invalid for a venue without a display", code, msg)
	}
}

func TestCheckRowVenueRefusalsAndDisplay(t *testing.T) {
	verb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		if _, _, _, err := cc.Exec().RunCapture(ctx, "true"); err == nil || !strings.Contains(err.Error(), "venue shell does not serve exec") {
			t.Errorf("Exec refusal = %v", err)
		}
		if _, err := cc.ResolveEndpoint(ctx, 9999); err == nil || !strings.Contains(err.Error(), "does not serve forward") {
			t.Errorf("forward refusal = %v", err)
		}
		if _, err := cc.ResolveGraphicsEndpoint(ctx, "vnc"); err == nil || !strings.Contains(err.Error(), "does not serve display") {
			t.Errorf("display refusal = %v", err)
		}
		return spec.CheckOutput{}
	}}
	wire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["copy"]},"phase":"deployment"}`
	out, err := probeRow(verb).Check(hostContext(t, &venueHost{refuse: "venue shell does not serve exec"}), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if code, msg := checkErrorCode(t, out, err); code != "invalid" || msg != "venue shell does not serve exec" {
		t.Fatalf("error = %s %q, want core's", code, msg)
	}

	displayVerb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		if _, err := cc.ResolveGraphicsEndpoint(ctx, "vnc"); err == nil || !strings.Contains(err.Error(), "vmi-ticket") {
			t.Errorf("ResolveGraphicsEndpoint without a host service = %v, want the secret refusal", err)
		}
		if _, err := cc.ResolveEndpoint(ctx, 1234); err == nil {
			t.Error("a port was resolved without core")
		}
		if _, _, _, err := cc.Exec().RunCapture(ctx, "true"); err == nil {
			t.Error("a command ran without core")
		}
		return spec.CheckOutput{Stdout: "ok"}
	}}
	displayWire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["exec","forward","display"],"display":{"socket":"/run/vnc.sock","secret":"vmi-ticket"}},"phase":"deployment"}`
	out, err = probeRow(displayVerb).Check(context.Background(), &pb.CheckInput{Check: []byte(displayWire), HeaderJson: probeHeader(t, "verb:probe")})
	if code, msg := checkErrorCode(t, out, err); code != "unavailable" {
		t.Fatalf("error = %s %q, want unavailable", code, msg)
	}
	// A display without a secret resolves both forms.
	noSecretVerb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		ep, err := cc.ResolveGraphicsEndpoint(ctx, "vnc")
		if err != nil {
			t.Errorf("ResolveGraphicsEndpoint: %v", err)
			return spec.CheckOutput{}
		}
		if ep.Socket != "/run/vnc.sock" || ep.Addr != "" || ep.Password != "" {
			t.Errorf("display = %+v", ep)
		}
		return spec.CheckOutput{Stdout: "ok"}
	}}
	noSecretWire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["display"],"display":{"socket":"/run/vnc.sock"}},"phase":"deployment"}`
	out, err = probeRow(noSecretVerb).Check(context.Background(), &pb.CheckInput{Check: []byte(noSecretWire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
	}
}

// A check whose command did not run, or was ended at the deadline, is an error. An observation with
// a status of its own could match `expect_non_zero` or `exit_status: 1`.
func TestCheckRowAnswersAnErrorWhenNothingWasObserved(t *testing.T) {
	verb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		_, _, exit, err := cc.Exec().RunCapture(ctx, "sleep 30")
		if err != nil {
			return spec.CheckOutput{ExitStatus: 1, Stderr: err.Error()}
		}
		return spec.CheckOutput{ExitStatus: exit}
	}}
	wire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	for code, h := range map[string]*venueHost{"invalid": {refuse: "venue shell does not serve exec"}, "deadline": {}} {
		t.Run(code, func(t *testing.T) {
			ctx := hostContext(t, h)
			if code == "deadline" {
				ended, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
				defer cancel()
				ctx = ended
			}
			out, err := probeRow(verb).Check(ctx, &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
			if got, msg := checkErrorCode(t, out, err); got != code {
				t.Errorf("error = %s %q, want the code %s", got, msg, code)
			}
		})
	}
}

// venueHost is core as a check sees it: it runs commands on this machine, forwards the ports it is
// told, holds one secret, and records the requests.
type venueHost struct {
	pb.UnimplementedCharlyServer
	forward map[string]string // an asked "host:port" and the address that reaches it
	secret  []byte
	refuse  string

	mu   sync.Mutex
	asks []string
}

func (h *venueHost) record(row string, in []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asks = append(h.asks, row+" "+string(in))
}

func (h *venueHost) asked() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.asks)
}

func (h *venueHost) Exec(stream pb.Charly_ExecServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	h.record("exec", first.GetInputJson())
	if h.refuse != "" {
		return status.Error(codes.InvalidArgument, h.refuse)
	}
	var in spec.ExecInput
	if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
		return err
	}
	argv := make([]string, len(in.Command))
	for i, a := range in.Command {
		argv[i] = string(a)
	}
	out, err := exec.CommandContext(stream.Context(), argv[0], argv[1:]...).Output()
	if err := stream.Context().Err(); err != nil {
		return err // as core does: a command that the end of the call killed has no exit status
	}
	exit := 0
	if e := (*exec.ExitError)(nil); errors.As(err, &e) {
		exit = e.ExitCode()
	} else if err != nil {
		return err
	}
	chunk, _ := json.Marshal(map[string]any{"chunk": map[string]any{"stream": "stdout", "data": out}})
	if err := stream.Send(&pb.TerminalFrame{StreamJson: chunk}); err != nil {
		return err
	}
	return stream.Send(&pb.TerminalFrame{StreamJson: fmt.Appendf(nil, `{"exit":{"exit_status":%d}}`, exit)})
}

func (h *venueHost) Forward(_ context.Context, in *pb.ForwardInput) (*pb.ForwardOutput, error) {
	h.record("forward", in.GetForward())
	var req spec.ForwardInput
	if err := json.Unmarshal(in.GetForward(), &req); err != nil {
		return nil, err
	}
	addr, ok := h.forward[fmt.Sprintf("%s:%d", req.Host, req.Port)]
	if !ok {
		return nil, callerror.Errorf("invalid", "venue shell does not serve forward")
	}
	out, err := json.Marshal(spec.ForwardOutput{Address: spec.Address(addr)})
	return &pb.ForwardOutput{Forward: out}, err
}

func (h *venueHost) Get(_ context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	h.record("get", in.GetGet())
	raw, err := json.Marshal(map[string]string{"secret": base64.StdEncoding.EncodeToString(h.secret)})
	return &pb.GetOutput{Get: raw}, err
}

// hostContext returns a call context whose executor reaches h, as core's is for a built-in verb. Its
// executor names a deployment, which a check must not ask for.
func hostContext(t *testing.T, h pb.CharlyServer) context.Context {
	t.Helper()
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, h)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return ContextWithExecutor(t.Context(), NewInProcExecutor(pb.NewCharlyClient(conn), "pod.web"))
}

func TestCheckRowResolvesDisplaySecretFromHost(t *testing.T) {
	hostCtx := hostContext(t, &venueHost{secret: []byte("ticket-1")})

	verb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		ep, err := cc.ResolveGraphicsEndpoint(ctx, "vnc")
		if err != nil {
			t.Errorf("ResolveGraphicsEndpoint: %v", err)
			return spec.CheckOutput{}
		}
		if ep.Addr != "127.0.0.1:5900" || ep.Password != "ticket-1" {
			t.Errorf("display = %+v", ep)
		}
		return spec.CheckOutput{Stdout: "ok"}
	}}
	wire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["display"],"display":{"address":"127.0.0.1:5900","secret":"vmi-ticket"}},"phase":"deployment"}`
	out, err := probeRow(verb).Check(hostCtx, &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
	}
}

func TestCheckRowRetiredLegs(t *testing.T) {
	verb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		if cc.Box() != "" || cc.Instance() != "" {
			t.Errorf("Box/Instance = %q/%q, want empty", cc.Box(), cc.Instance())
		}
		cc.AddBackground(123)
		if _, err := cc.ResolveImageLabel(ctx, "ai.opencharly.mcp_provide"); err == nil || !strings.Contains(err.Error(), "D-VENUE-5") {
			t.Errorf("ResolveImageLabel = %v, want the retirement error", err)
		}
		if _, err := cc.InvokeProvider(ctx, "kind", "vm", "session", nil, nil); err == nil || !strings.Contains(err.Error(), "api") {
			t.Errorf("InvokeProvider = %v, want the api-call error", err)
		}
		return spec.CheckOutput{}
	}}
	wire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	out, err := probeRow(verb).Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
	}
}

// A plugin server embeds *Meta and *CheckRow; the shallow CheckRow.Check is the row the one
// Charly service calls and Meta supplies describe and the unimplemented rows.
type exampleServer struct {
	*Meta
	*CheckRow
}

var _ pb.CharlyServer = (*exampleServer)(nil)

func TestCheckRowRefusesMissingHeaderOrKey(t *testing.T) {
	row := probeRow(probeVerb{run: func(context.Context, spec.CheckContext, *spec.Step) spec.CheckOutput {
		t.Fatal("RunVerb must not run without a call header and its method key")
		return spec.CheckOutput{}
	}})
	wire := `{"config":{"probe":{}},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	cases := []struct {
		name   string
		header []byte
		want   string
	}{
		{"absent_header", nil, "#CallHeader"},
		{"empty_header", []byte(`{}`), "#CallHeader"},
		{"header_without_key", []byte(`{"call_id":"` + callID + `","project":"sha256:` + strings.Repeat("a", 64) + `","deadline":"60s"}`), "#CallHeader: key"},
		{"header_with_a_field_it_does_not_have", append(bytes.TrimSuffix(probeHeader(t, "verb:probe"), []byte("}")), `,"later":1}`...), "#CallHeader: later"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := row.Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: tc.header})
			code, msg := checkErrorCode(t, out, err)
			if code != "invalid" || !strings.Contains(msg, tc.want) {
				t.Fatalf("error = %s %q, want invalid containing %q", code, msg, tc.want)
			}
		})
	}
}
