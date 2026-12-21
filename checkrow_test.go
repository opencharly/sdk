package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/opencharly/spec/checkhost"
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

func probeHeader(t *testing.T, key string) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"call_id": "call-1", "key": key, "project": "sha256:" + strings.Repeat("a", 64), "deadline": "60s",
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func checkErrorCode(t *testing.T, out *pb.CheckOutput) (string, string) {
	t.Helper()
	if len(out.GetErrorJson()) == 0 {
		t.Fatalf("want an #Error reply, got check output %q", out.GetCheck())
	}
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(out.GetErrorJson(), &e); err != nil {
		t.Fatalf("decode #Error: %v", err)
	}
	return e.Code, e.Message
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
		resp, err := cc.HTTPDo(ctx, spec.CheckHTTPRequest{Method: "GET", URL: srv.URL})
		if err != nil || resp.Status != 200 || string(resp.Body) != "pong" {
			t.Errorf("HTTPDo = %+v, %v", resp, err)
		}
		return spec.CheckOutput{Stdout: "observed", ExitStatus: 0}
	}}
	row := NewCheckRow(verb)
	wire := `{"config":{"port":22},"venue":{"shell":{},"access":["exec","forward"]},"run_as":"arch","phase":"deployment","os":["fedora-43","fedora"],"dial_timeout":"5s","endpoint":{"page":{"host":"127.0.0.1","port":8080,"transport":"tcp","protocol":"http","path":"/"}}}`
	out, err := row.Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.GetErrorJson()) != 0 {
		t.Fatalf("#Error reply: %s", out.GetErrorJson())
	}
	if out.GetCallId() != "call-1" {
		t.Errorf("CallId = %q, want call-1", out.GetCallId())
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
	if !strings.Contains(gotExec, "hello") || gotEndpoint != "127.0.0.1:8080" {
		t.Errorf("exec %q endpoint %q", gotExec, gotEndpoint)
	}
}

func TestCheckRowModeFollowsPhase(t *testing.T) {
	verb := probeVerb{run: func(_ context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		if cc.Mode() != spec.CheckModeBox {
			t.Errorf("Mode = %v, want box for phase artifact", cc.Mode())
		}
		return spec.CheckOutput{}
	}}
	wire := `{"config":{},"venue":{"shell":{},"access":["exec"]},"phase":"artifact"}`
	out, err := NewCheckRow(verb).Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
	}
}

func TestCheckRowRefusesInvalidInput(t *testing.T) {
	row := NewCheckRow(probeVerb{run: func(context.Context, spec.CheckContext, *spec.Step) spec.CheckOutput {
		t.Fatal("RunVerb must not run for an invalid input")
		return spec.CheckOutput{}
	}})
	cases := []struct {
		name, wire, wantMsg string
	}{
		{"missing_phase", `{"config":{},"venue":{"shell":{},"access":["exec"]}}`, "phase"},
		{"fractional_port", `{"config":{},"venue":{"ssh":{"host":"fixture.invalid","port":22.5},"access":["exec"]},"phase":"deployment"}`, "venue"},
		{"not_json", `{`, "decode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := row.Check(context.Background(), &pb.CheckInput{Check: []byte(tc.wire), HeaderJson: probeHeader(t, "verb:probe")})
			if err != nil {
				t.Fatal(err)
			}
			code, msg := checkErrorCode(t, out)
			if code != "invalid" || !strings.Contains(msg, tc.wantMsg) {
				t.Fatalf("error = %s %q, want invalid containing %q", code, msg, tc.wantMsg)
			}
			if out.GetCallId() != "call-1" {
				t.Errorf("CallId = %q on the error reply", out.GetCallId())
			}
		})
	}
}

func TestCheckRowRefusesWrongKey(t *testing.T) {
	row := NewCheckRow(probeVerb{run: func(context.Context, spec.CheckContext, *spec.Step) spec.CheckOutput {
		t.Fatal("RunVerb must not run for another key")
		return spec.CheckOutput{}
	}})
	wire := `{"config":{},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	out, err := row.Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:other")})
	if err != nil {
		t.Fatal(err)
	}
	code, msg := checkErrorCode(t, out)
	if code != "invalid" || !strings.Contains(msg, "verb:other") {
		t.Fatalf("error = %s %q", code, msg)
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
	wire := `{"config":{},"venue":{"shell":{},"access":["copy"]},"phase":"deployment"}`
	out, err := NewCheckRow(verb).Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
	}

	displayVerb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
		if _, err := cc.ResolveGraphicsEndpoint(ctx, "vnc"); err == nil || !strings.Contains(err.Error(), "vmi-ticket") {
			t.Errorf("ResolveGraphicsEndpoint without a host service = %v, want the secret refusal", err)
		}
		addr, err := cc.ResolveEndpoint(ctx, 1234)
		if err != nil || addr != "127.0.0.1:1234" {
			t.Errorf("forward = %q, %v", addr, err)
		}
		return spec.CheckOutput{Stdout: "ok"}
	}}
	displayWire := `{"config":{},"venue":{"shell":{},"access":["exec","forward","display"],"display":{"socket":"/run/vnc.sock","secret":"vmi-ticket"}},"phase":"deployment"}`
	out, err = NewCheckRow(displayVerb).Check(context.Background(), &pb.CheckInput{Check: []byte(displayWire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil {
		t.Fatal(err)
	}
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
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
	noSecretWire := `{"config":{},"venue":{"shell":{},"access":["display"],"display":{"socket":"/run/vnc.sock"}},"phase":"deployment"}`
	out, err = NewCheckRow(noSecretVerb).Check(context.Background(), &pb.CheckInput{Check: []byte(noSecretWire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
	}
}

type secretHost struct {
	pb.UnimplementedCharlyServer
	value []byte
}

func (h *secretHost) Get(_ context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	var key struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(in.GetGet(), &key); err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(map[string]string{"secret": base64.StdEncoding.EncodeToString(h.value)})
	return &pb.GetOutput{Get: raw}, nil
}

func TestCheckRowResolvesDisplaySecretFromHost(t *testing.T) {
	dir, err := os.MkdirTemp("", "cr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := dir + "/host.sock"
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, &secretHost{value: []byte("ticket-1")})
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()
	// The check row reaches the host's secret row through the executor its call context carries.
	conn, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	hostCtx := ContextWithExecutor(context.Background(), NewInProcExecutor(pb.NewCharlyClient(conn), ""))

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
	wire := `{"config":{},"venue":{"shell":{},"access":["display"],"display":{"address":"127.0.0.1:5900","secret":"vmi-ticket"}},"phase":"deployment"}`
	out, err := NewCheckRow(verb).Check(hostCtx, &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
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
	wire := `{"config":{},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	out, err := NewCheckRow(verb).Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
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
	row := NewCheckRow(probeVerb{run: func(context.Context, spec.CheckContext, *spec.Step) spec.CheckOutput {
		t.Fatal("RunVerb must not run without a call header and its method key")
		return spec.CheckOutput{}
	}})
	wire := `{"config":{},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	cases := []struct {
		name   string
		header []byte
		want   string
	}{
		{"absent_header", nil, "missing call header"},
		{"empty_header", []byte(`{}`), "no key"},
		{"header_without_key", []byte(`{"call_id":"call-1"}`), "no key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := row.Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: tc.header})
			if err != nil {
				t.Fatal(err)
			}
			code, msg := checkErrorCode(t, out)
			if code != "invalid" || !strings.Contains(msg, tc.want) {
				t.Fatalf("error = %s %q, want invalid containing %q", code, msg, tc.want)
			}
		})
	}
}

func TestCheckRowForwardDescriptorForContainerAndSSH(t *testing.T) {
	orig := openForward
	defer func() { openForward = orig }()

	cases := []struct {
		name     string
		wire     string
		wantAddr string
		wantDesc spec.VenueDescriptor
	}{
		{
			name:     "container",
			wire:     `{"config":{},"venue":{"container":{"driver":"podman","name":"web"},"access":["exec","forward"]},"phase":"deployment"}`,
			wantAddr: "127.0.0.1:4321",
			wantDesc: spec.VenueDescriptor{Kind: "container", Engine: "podman", ContainerName: "web"},
		},
		{
			name:     "ssh_options_port_user",
			wire:     `{"config":{},"venue":{"ssh":{"host":"fixture.invalid","port":2222,"user":"arch","option":{"StrictHostKeyChecking":"accept-new","ServerAliveInterval":"30"}},"access":["exec","forward"]},"phase":"deployment"}`,
			wantAddr: "127.0.0.1:4322",
			wantDesc: spec.VenueDescriptor{
				Kind: "ssh", Host: "fixture.invalid", Port: 2222, User: "arch",
				Args: []string{"-o", "ServerAliveInterval=30", "-o", "StrictHostKeyChecking=accept-new"},
			},
		},
		{
			name:     "ssh_default_port",
			wire:     `{"config":{},"venue":{"ssh":{"host":"fixture.invalid"},"access":["exec","forward"]},"phase":"deployment"}`,
			wantAddr: "127.0.0.1:4322",
			wantDesc: spec.VenueDescriptor{Kind: "ssh", Host: "fixture.invalid", Port: 22},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotDesc spec.VenueDescriptor
			var gotPort int
			openForward = func(desc spec.VenueDescriptor, port int) (*checkhost.CheckEndpoint, error) {
				gotDesc = desc
				gotPort = port
				return &checkhost.CheckEndpoint{Addr: tc.wantAddr}, nil
			}
			verb := probeVerb{run: func(ctx context.Context, cc spec.CheckContext, _ *spec.Step) spec.CheckOutput {
				addr, err := cc.ResolveEndpoint(ctx, 8080)
				if err != nil {
					t.Errorf("ResolveEndpoint: %v", err)
					return spec.CheckOutput{}
				}
				return spec.CheckOutput{Stdout: addr}
			}}
			out, err := NewCheckRow(verb).Check(context.Background(), &pb.CheckInput{Check: []byte(tc.wire), HeaderJson: probeHeader(t, "verb:probe")})
			if err != nil || len(out.GetErrorJson()) != 0 {
				t.Fatalf("err=%v reply=%s", err, out.GetErrorJson())
			}
			var verdict spec.CheckOutput
			if err := json.Unmarshal(out.GetCheck(), &verdict); err != nil {
				t.Fatal(err)
			}
			if verdict.Stdout != tc.wantAddr {
				t.Fatalf("addr = %q, want %q", verdict.Stdout, tc.wantAddr)
			}
			if gotPort != 8080 {
				t.Errorf("forward port = %d, want 8080", gotPort)
			}
			if !reflect.DeepEqual(gotDesc, tc.wantDesc) {
				t.Errorf("descriptor = %+v, want %+v", gotDesc, tc.wantDesc)
			}
		})
	}
}
