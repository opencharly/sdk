package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// relayTestClient is a minimal pb.CharlyClient double: each RPC captures its input and returns
// the configured reply. The embedded nil interface makes an unexpected RPC panic loudly.
type relayTestClient struct {
	pb.CharlyClient
	resolve  func(*pb.ResolveInput) (*pb.ResolveOutput, error)
	validate func(*pb.ValidateInput) (*pb.ValidateOutput, error)
	call     func(*pb.CallInput) (*pb.CallOutput, error)
	migrate  func(*pb.MigrateInput) (*pb.MigrateOutput, error)
	check    func(*pb.CheckInput) (*pb.CheckOutput, error)
	venue    func(*pb.VenueInput) (*pb.VenueOutput, error)
	closure  func(*pb.ClosureInput) (*pb.ClosureOutput, error)
	lease    func(*pb.LeaseInput) (*pb.LeaseOutput, error)
	project  func(*pb.ProjectInput) (*pb.ProjectOutput, error)
}

func (c relayTestClient) Project(_ context.Context, in *pb.ProjectInput, _ ...grpc.CallOption) (*pb.ProjectOutput, error) {
	if c.project == nil {
		return nil, &unexpectedRPCCall{name: "project"}
	}
	return c.project(in)
}

func (c relayTestClient) Resolve(_ context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	if c.resolve == nil {
		return nil, &unexpectedRPCCall{name: "resolve"}
	}
	return c.resolve(in)
}

func (c relayTestClient) Validate(_ context.Context, in *pb.ValidateInput, _ ...grpc.CallOption) (*pb.ValidateOutput, error) {
	if c.validate == nil {
		return nil, &unexpectedRPCCall{name: "validate"}
	}
	return c.validate(in)
}

func (c relayTestClient) Call(_ context.Context, in *pb.CallInput, _ ...grpc.CallOption) (*pb.CallOutput, error) {
	if c.call == nil {
		return nil, &unexpectedRPCCall{name: "call"}
	}
	return c.call(in)
}

func (c relayTestClient) Migrate(_ context.Context, in *pb.MigrateInput, _ ...grpc.CallOption) (*pb.MigrateOutput, error) {
	if c.migrate == nil {
		return nil, &unexpectedRPCCall{name: "migrate"}
	}
	return c.migrate(in)
}

func (c relayTestClient) Check(_ context.Context, in *pb.CheckInput, _ ...grpc.CallOption) (*pb.CheckOutput, error) {
	if c.check == nil {
		return nil, &unexpectedRPCCall{name: "check"}
	}
	return c.check(in)
}

func (c relayTestClient) Venue(_ context.Context, in *pb.VenueInput, _ ...grpc.CallOption) (*pb.VenueOutput, error) {
	if c.venue == nil {
		return nil, &unexpectedRPCCall{name: "venue"}
	}
	return c.venue(in)
}

func (c relayTestClient) Closure(_ context.Context, in *pb.ClosureInput, _ ...grpc.CallOption) (*pb.ClosureOutput, error) {
	if c.closure == nil {
		return nil, &unexpectedRPCCall{name: "closure"}
	}
	return c.closure(in)
}

func (c relayTestClient) Lease(_ context.Context, in *pb.LeaseInput, _ ...grpc.CallOption) (*pb.LeaseOutput, error) {
	if c.lease == nil {
		return nil, &unexpectedRPCCall{name: "lease"}
	}
	return c.lease(in)
}

type unexpectedRPCCall struct{ name string }

func (e *unexpectedRPCCall) Error() string { return "unexpected RPC: " + e.name }

func relayTestCtx() context.Context {
	return ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`))
}

func testRefs() map[string]spec.Resolved {
	return map[string]spec.Resolved{
		"db": {Kind: "pod", Digest: spec.Digest("sha256:" + strings.Repeat("a", 64)), Value: spec.Opaque{"image": "postgres"}},
	}
}

// TestResolveSendsDesignNodeInput proves the relay payload is DESIGN's #NodeInput: identity is the
// caller's authored #Ref, body is the method body and the required reference map is present. It
// fails if the relay sends a bare identity without the reference map.
func TestResolveSendsDesignNodeInput(t *testing.T) {
	var gotRaw []byte
	client := relayTestClient{resolve: func(in *pb.ResolveInput) (*pb.ResolveOutput, error) {
		gotRaw = in.GetResolve()
		if key := relayKeyOf(t, in.GetHeaderJson()); key != "kind:local" {
			t.Fatalf("call-header key = %q, want kind:local", key)
		}
		return &pb.ResolveOutput{Resolve: []byte(`{"value":{"dir":"/cache/x"}}`)}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	in, err := NewNodeInput("web-node", testRefs(), spec.PluginArtifactTransferRequest{Dir: "/layout", Ref: "github.com/o/r"})
	if err != nil {
		t.Fatalf("NewNodeInput: %v", err)
	}
	value, err := ex.Resolve(relayTestCtx(), "kind:local", in)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if string(value) != `{"dir":"/cache/x"}` {
		t.Fatalf("value = %s, want the decoded reply value", value)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(gotRaw, &got); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if len(got) != 3 || got["identity"] == nil || got["body"] == nil || got["reference"] == nil {
		t.Fatalf("payload = %s, want exactly identity, body and reference", gotRaw)
	}
	var identity string
	if err := json.Unmarshal(got["identity"], &identity); err != nil {
		t.Fatal(err)
	}
	if identity != "web-node" {
		t.Fatalf("identity = %q, want authored node web-node, never the registry key kind:local", identity)
	}
	var refs map[string]spec.Resolved
	if err := json.Unmarshal(got["reference"], &refs); err != nil {
		t.Fatal(err)
	}
	if refs["db"].Kind != "pod" || refs["db"].Value["image"] != "postgres" {
		t.Fatalf("reference = %+v, want the caller's resolved linked reference", refs)
	}
}

func TestValidateSendsDesignNodeInput(t *testing.T) {
	var got spec.NodeInput
	client := relayTestClient{validate: func(in *pb.ValidateInput) (*pb.ValidateOutput, error) {
		if err := json.Unmarshal(in.GetValidate(), &got); err != nil {
			t.Fatal(err)
		}
		return &pb.ValidateOutput{Validate: []byte(`{"diagnostic":[]}`)}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	in, err := NewNodeInput("web-node", map[string]spec.Resolved{}, map[string]string{"kind": "egress", "label": "x", "mode": "text", "data": "ok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ex.Validate(relayTestCtx(), "kind:egress", in); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got.Identity != "web-node" || got.Reference == nil || got.Body["label"] != "x" {
		t.Fatalf("validate payload = %+v, want authored identity, non-nil reference map and body", got)
	}
}

// TestRelayRefusesInventedIdentity proves a registry key or a filesystem path is refused at the
// source (D-LAW-5): no RPC is sent when identity is not DESIGN's #Ref.
func TestRelayRefusesInventedIdentity(t *testing.T) {
	sent := 0
	client := relayTestClient{
		resolve: func(*pb.ResolveInput) (*pb.ResolveOutput, error) {
			sent++
			return &pb.ResolveOutput{}, nil
		},
		migrate: func(*pb.MigrateInput) (*pb.MigrateOutput, error) {
			sent++
			return &pb.MigrateOutput{}, nil
		},
	}
	ex := NewInProcExecutor(client, "test")
	body := spec.Opaque{"x": 1}
	for _, identity := range []spec.Ref{"kind:local", "/tmp/derived-view", ""} {
		in := spec.NodeInput{Identity: identity, Body: body, Reference: map[string]spec.Resolved{}}
		if _, err := ex.Resolve(relayTestCtx(), "kind:local", in); err == nil || !strings.Contains(err.Error(), "#Ref") {
			t.Errorf("Resolve identity %q: err = %v, want a #Ref refusal", identity, err)
		}
		mig := MigrateInput{Identity: identity, Body: body}
		if _, err := ex.Migrate(relayTestCtx(), "kind:migrate", mig); err == nil || !strings.Contains(err.Error(), "#Ref") {
			t.Errorf("Migrate identity %q: err = %v, want a #Ref refusal", identity, err)
		}
	}
	if sent != 0 {
		t.Fatalf("sent %d RPCs with a non-#Ref identity, want 0", sent)
	}
}

func TestNodeInputRequiresReferenceMapAndBody(t *testing.T) {
	if _, err := NewNodeInput("web", nil, map[string]any{}); err == nil {
		t.Fatal("NewNodeInput accepted a nil reference map; #NodeInput.reference is required")
	}
	if _, err := NewNodeInput("web", map[string]spec.Resolved{}, nil); err == nil {
		t.Fatal("NewNodeInput accepted a nil body")
	}
	if _, err := NewNodeInput("web", map[string]spec.Resolved{}, []string{"not", "an", "object"}); err == nil {
		t.Fatal("NewNodeInput accepted a non-object body; #Opaque is an object")
	}
}

func TestMigrateSendsDesignMigrateInput(t *testing.T) {
	var gotRaw []byte
	client := relayTestClient{migrate: func(in *pb.MigrateInput) (*pb.MigrateOutput, error) {
		gotRaw = in.GetMigrate()
		return &pb.MigrateOutput{Migrate: []byte(`{"body":{"description":"after"}}`)}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	in, err := NewMigrateInput("cache-node", map[string]any{"args": []string{"--project-only"}})
	if err != nil {
		t.Fatal(err)
	}
	body, err := ex.Migrate(relayTestCtx(), "kind:migrate", in)
	if err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if string(body) != `{"description":"after"}` {
		t.Fatalf("body = %s, want migrated body", body)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(gotRaw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["identity"] == nil || got["body"] == nil {
		t.Fatalf("migrate payload = %s, want exactly identity and body (#MigrateInput)", gotRaw)
	}
	var identity string
	if err := json.Unmarshal(got["identity"], &identity); err != nil {
		t.Fatal(err)
	}
	if identity != "cache-node" {
		t.Fatalf("identity = %q, want authored cache-node, never the derived-view path", identity)
	}
}

func TestCallSendsDesignCallInput(t *testing.T) {
	var gotRaw []byte
	client := relayTestClient{call: func(in *pb.CallInput) (*pb.CallOutput, error) {
		gotRaw = in.GetCall()
		return &pb.CallOutput{Call: []byte(`{"reply":{"value":"s3cr3t"}}`)}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	in, err := NewCallInput(map[string]string{"method": "resolve", "key": "k"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := ex.Call(relayTestCtx(), "api:credential", in)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if string(reply) != `{"value":"s3cr3t"}` {
		t.Fatalf("reply = %s", reply)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(gotRaw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["request"] == nil {
		t.Fatalf("call payload = %s, want exactly request (#CallInput, never #NodeInput)", gotRaw)
	}
}

func relayKeyOf(t *testing.T, headerJSON []byte) string {
	t.Helper()
	var h struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		t.Fatalf("decode header: %v", err)
	}
	return h.Key
}

// TestCheckSendsDesignCheckInput proves the relay carries the released #CheckInput and keeps the
// served call's call_id while setting the target key to the verb's registry key.
func TestCheckSendsDesignCheckInput(t *testing.T) {
	var gotRaw, gotHeader []byte
	client := relayTestClient{check: func(in *pb.CheckInput) (*pb.CheckOutput, error) {
		gotRaw = in.GetCheck()
		gotHeader = in.GetHeaderJson()
		return &pb.CheckOutput{Check: []byte(`{"exit_status":0,"stdout":"hi"}`), CallId: "test-call"}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	in := spec.CheckInput{
		Config: spec.Opaque{"http": map[string]any{"url": "http://127.0.0.1/"}},
		Venue: spec.VenueOutput{
			"shell":  map[string]any{},
			"access": []any{"exec"},
		},
		Phase:        "deployment",
		Dial_timeout: "3s",
	}
	out, err := ex.Check(relayTestCtx(), "verb:http", in)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if out.ExitStatus != 0 || out.Stdout != "hi" {
		t.Fatalf("output = %+v, want decoded #CheckOutput", out)
	}
	if got := relayKeyOf(t, gotHeader); got != "verb:http" {
		t.Fatalf("call-header key = %q, want verb:http", got)
	}
	var h struct {
		CallID string `json:"call_id"`
		Key    string `json:"key"`
	}
	if err := json.Unmarshal(gotHeader, &h); err != nil {
		t.Fatal(err)
	}
	if h.CallID != "test-call" {
		t.Fatalf("relayed call_id = %q, want the served call id", h.CallID)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(gotRaw, &got); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"config", "venue", "phase", "dial_timeout"} {
		if got[field] == nil {
			t.Errorf("#CheckInput payload missing %q: %s", field, gotRaw)
		}
	}
}

// TestAPluginGetsTheWholeErrorOfARow: a refusal of core reaches the plugin with its code and everything else the
// #Error says, and stays that #Error when the plugin adds words of its own and passes it on (D-PROTO-7).
func TestAPluginGetsTheWholeErrorOfARow(t *testing.T) {
	said := spec.Error{Code: "denied", Message: "not permitted for this caller", Identity: "web"}
	core := relayTestClient{check: func(*pb.CheckInput) (*pb.CheckOutput, error) { return nil, &callerror.Error{Said: said} }}
	_, err := NewInProcExecutor(core, "test").Check(relayTestCtx(), "verb:secret", spec.CheckInput{Config: spec.Opaque{}, Venue: spec.VenueOutput{"shell": map[string]any{}, "access": []any{}}})
	if err == nil || !strings.Contains(err.Error(), "check verb:secret") {
		t.Fatalf("%v, want an error that names the row and the key", err)
	}
	passed := callerror.Answer(fmt.Errorf("read the token: %w", err))
	var got *callerror.Error
	if status.Code(passed) != codes.PermissionDenied || !errors.As(callerror.Received(passed, nil), &got) || !reflect.DeepEqual(got.Said, said) {
		t.Errorf("passed on with the status %s and %+v, want %+v", status.Code(passed), got, said)
	}
}

// TestCheckRefusesEmptySuccessEnvelope proves an absent observation is not a zero-exit pass:
// no row error and an empty Check payload is a protocol error, while an explicit {"exit_status":0}
// observation is accepted.
func TestCheckRefusesEmptySuccessEnvelope(t *testing.T) {
	client := relayTestClient{check: func(*pb.CheckInput) (*pb.CheckOutput, error) {
		return &pb.CheckOutput{}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	if _, err := ex.Check(relayTestCtx(), "verb:http", spec.CheckInput{Config: spec.Opaque{}, Venue: spec.VenueOutput{"shell": map[string]any{}, "access": []any{}}}); err == nil || !strings.Contains(err.Error(), "empty #CheckOutput") {
		t.Fatalf("empty success envelope error = %v, want a protocol error naming the empty #CheckOutput", err)
	}
	explicit := relayTestClient{check: func(*pb.CheckInput) (*pb.CheckOutput, error) {
		return &pb.CheckOutput{Check: []byte(`{"exit_status":0}`)}, nil
	}}
	if out, err := NewInProcExecutor(explicit, "test").Check(relayTestCtx(), "verb:http", spec.CheckInput{Config: spec.Opaque{}, Venue: spec.VenueOutput{"shell": map[string]any{}, "access": []any{}}}); err != nil || out.ExitStatus != 0 {
		t.Fatalf("explicit zero-exit observation = %+v, err=%v; want accepted with ExitStatus 0", out, err)
	}
}

// TestVenueRelaysNodeInputAndDecodesOutput proves the venue relay carries DESIGN's #NodeInput
// under the call header's key and returns the decoded #VenueOutput — the typed display endpoint
// of D-VENUE-5 included, with the secret's name and never its value.
func TestVenueRelaysNodeInputAndDecodesOutput(t *testing.T) {
	var got spec.NodeInput
	var gotKey string
	client := relayTestClient{venue: func(in *pb.VenueInput) (*pb.VenueOutput, error) {
		gotKey = relayKeyOf(t, in.GetHeaderJson())
		if err := json.Unmarshal(in.GetVenue(), &got); err != nil {
			t.Fatal(err)
		}
		return &pb.VenueOutput{Venue: []byte(`{"ssh":{"host":"10.0.0.2","port":22},"access":["exec","display"],"display":{"address":"127.0.0.1:5900","secret":"vnc-ticket"}}`)}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	in, err := NewNodeInput("check-web-shell-vm", testRefs(), map[string]any{"kind": "vm", "from": "web-shell-vm"})
	if err != nil {
		t.Fatalf("NewNodeInput: %v", err)
	}
	venue, err := ex.Venue(relayTestCtx(), "kind:vm", in)
	if err != nil {
		t.Fatalf("Venue: %v", err)
	}
	if gotKey != "kind:vm" {
		t.Fatalf("call-header key = %q, want kind:vm", gotKey)
	}
	if got.Identity != "check-web-shell-vm" || got.Reference == nil || got.Body["from"] != "web-shell-vm" {
		t.Fatalf("venue payload = %+v, want authored identity, non-nil reference map and body", got)
	}
	display, ok := venue["display"].(map[string]any)
	if !ok || display["address"] != "127.0.0.1:5900" || display["secret"] != "vnc-ticket" {
		t.Fatalf("venue output = %+v, want the decoded #VenueOutput with the typed display endpoint", venue)
	}
	if len(display) != 2 {
		t.Fatalf("display = %+v, want only address and the secret name", display)
	}
}

// TestVenueRefusesInvalidNodeInput proves the relay never sends a bare identity or a path as a
// node identity: an invalid #NodeInput is refused before any RPC.
func TestVenueRefusesInvalidNodeInput(t *testing.T) {
	ex := NewInProcExecutor(relayTestClient{}, "test")
	if _, err := ex.Venue(relayTestCtx(), "kind:vm", spec.NodeInput{Identity: "kind:vm", Body: spec.Opaque{"a": 1}}); err == nil {
		t.Fatal("Venue accepted a registry key as the node identity")
	}
	if _, err := ex.Venue(relayTestCtx(), "kind:vm", spec.NodeInput{Identity: "check-web", Body: spec.Opaque{"a": 1}}); err == nil {
		t.Fatal("Venue accepted a #NodeInput with no reference map")
	}
}

// TestVenueSurfacesHostDenialAndRefusesEmptyReply proves a denied venue reply is surfaced as the
// row error and an absent #VenueOutput is a protocol error.
func TestVenueSurfacesHostDenialAndRefusesEmptyReply(t *testing.T) {
	denied := relayTestClient{venue: func(*pb.VenueInput) (*pb.VenueOutput, error) {
		return nil, callerror.Errorf("denied", "kind:vm venue is not permitted for this caller")
	}}
	in, err := NewNodeInput("check-web-shell-vm", map[string]spec.Resolved{}, map[string]any{"kind": "vm"})
	if err != nil {
		t.Fatal(err)
	}
	ex := NewInProcExecutor(denied, "test")
	if _, err := ex.Venue(relayTestCtx(), "kind:vm", in); err == nil || !strings.Contains(err.Error(), "denied") || !strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("Venue denial error = %v, want the host's denied row error surfaced", err)
	}
	empty := relayTestClient{venue: func(*pb.VenueInput) (*pb.VenueOutput, error) {
		return &pb.VenueOutput{}, nil
	}}
	if _, err := NewInProcExecutor(empty, "test").Venue(relayTestCtx(), "kind:vm", in); err == nil || !strings.Contains(err.Error(), "empty #VenueOutput") {
		t.Fatalf("empty reply error = %v, want a protocol error naming the empty #VenueOutput", err)
	}
}

// TestClosureAsksTheClosureRowAndDecodesTheReport proves Executor.Closure sends the empty
// #ClosureInput under the call header's `host:closure` key and decodes the reply into the typed
// spec.ClosureOutput (D-PLUG-6, §4.6): every field of a closure plugin survives the wire.
func TestClosureAsksTheClosureRowAndDecodesTheReport(t *testing.T) {
	var gotIn, gotHdr []byte
	client := relayTestClient{closure: func(in *pb.ClosureInput) (*pb.ClosureOutput, error) {
		gotIn, gotHdr = in.GetClosure(), in.GetHeaderJson()
		return &pb.ClosureOutput{Closure: []byte(`{"plugin":[{"word":"vm","repo":"opencharly/plugin-vm","rev":"3f1c0a9d2b4e6f8091a2b3c4d5e6f708192a3b4c","tag":["main","v2026.276.1100"],"via":[["vm"]],"provide":["kind:vm"],"used":true,"run":"binary"}]}`)}, nil
	}}
	out, err := NewInProcExecutor(client, "test").Closure(relayTestCtx())
	if err != nil {
		t.Fatalf("Closure: %v", err)
	}
	if string(gotIn) != "{}" {
		t.Errorf("closure payload = %s, want the empty #ClosureInput {}", gotIn)
	}
	if !strings.Contains(string(gotHdr), `"key":"host:closure"`) {
		t.Errorf("closure header = %s, want key host:closure", gotHdr)
	}
	if len(out.Plugin) != 1 {
		t.Fatalf("closure plugins = %+v, want exactly one", out.Plugin)
	}
	p := out.Plugin[0]
	if p.Word != "vm" || p.Repo != "opencharly/plugin-vm" || p.Rev != "3f1c0a9d2b4e6f8091a2b3c4d5e6f708192a3b4c" || len(p.Tag) != 2 || p.Tag[0] != "main" || p.Tag[1] != "v2026.276.1100" || !p.Used || p.Run != "binary" ||
		len(p.Via) != 1 || len(p.Via[0]) != 1 || p.Via[0][0] != "vm" || len(p.Provide) != 1 || p.Provide[0] != "kind:vm" {
		t.Errorf("decoded plugin = %+v, want every field of the reply", p)
	}
}

// TestProjectAsksForTheIdentityAndDecodesTheReply proves Executor.Project sends the identity under
// the key `host:project`, gives the resolved project back, and hands on the error of core (D-PROTO-13).
func TestProjectAsksForTheIdentityAndDecodesTheReply(t *testing.T) {
	var gotIn, gotHdr []byte
	client := relayTestClient{project: func(in *pb.ProjectInput) (*pb.ProjectOutput, error) {
		gotIn, gotHdr = in.GetProject(), in.GetHeaderJson()
		return &pb.ProjectOutput{Project: []byte(`{"kind":"box"}`)}, nil
	}}
	out, err := NewInProcExecutor(client, "test").Project(relayTestCtx(), "github.com/opencharly/app")
	if err != nil {
		t.Fatal(err)
	}
	if string(gotIn) != `{"identity":"github.com/opencharly/app"}` || !strings.Contains(string(gotHdr), `"key":"host:project"`) {
		t.Errorf("project asked with %s under %s, want the identity under host:project", gotIn, gotHdr)
	}
	if out.Kind != "box" {
		t.Errorf("the resolved project = %+v, want the reply", out)
	}
	denied := relayTestClient{project: func(*pb.ProjectInput) (*pb.ProjectOutput, error) {
		return nil, callerror.Errorf("denied", "host:project is not permitted for this caller")
	}}
	if _, err := NewInProcExecutor(denied, "test").Project(relayTestCtx(), "x"); err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Errorf("the error of core = %v, want it handed on", err)
	}
}

// TestClosureReportsAnEmptyProjectAsAnEmptyList proves an empty project's reply `{"plugin":[]}` is
// accepted as a non-nil empty list, while a reply with no plugin list (`{}`, `{"plugin":null}`, no
// payload at all) is refused with an error naming the closure row: core owes an initialized list,
// and a null or absent one is a protocol error, never a success (D-PLUG-6).
func TestClosureReportsAnEmptyProjectAsAnEmptyList(t *testing.T) {
	ask := func(raw string) (spec.ClosureOutput, error) {
		client := relayTestClient{closure: func(*pb.ClosureInput) (*pb.ClosureOutput, error) {
			return &pb.ClosureOutput{Closure: []byte(raw)}, nil
		}}
		return NewInProcExecutor(client, "test").Closure(relayTestCtx())
	}
	out, err := ask(`{"plugin":[]}`)
	if err != nil || out.Plugin == nil || len(out.Plugin) != 0 {
		t.Fatalf(`{"plugin":[]} = %+v, err=%v; want a non-nil empty list and no error`, out, err)
	}
	for _, raw := range []string{`{"plugin":null}`, `{}`, ``} {
		if _, err := ask(raw); err == nil || !strings.Contains(err.Error(), "closure") {
			t.Errorf("reply %q: err = %v, want an error naming the closure row", raw, err)
		}
	}
}

// TestClosureSurfacesHostDenial proves a #Error the host returns on the closure row is the
// call's error, not an empty closure.
func TestClosureSurfacesHostDenial(t *testing.T) {
	client := relayTestClient{closure: func(*pb.ClosureInput) (*pb.ClosureOutput, error) {
		return nil, callerror.Errorf("denied", "no project")
	}}
	if _, err := NewInProcExecutor(client, "test").Closure(relayTestCtx()); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("host denial error = %v, want the host's #Error surfaced", err)
	}
}

// TestLeaseAsksTheLeaseRowAndDecodesTheAnswer proves Executor.Lease sends the request key under
// the call header's `host:lease` key and decodes the answer into the typed spec.LeaseOutput
// (D-HW-4, §4.6): a stranded record with its reason, a resumed holder and a left holder survive
// the wire.
func TestLeaseAsksTheLeaseRowAndDecodesTheAnswer(t *testing.T) {
	var gotIn, gotHdr []byte
	client := relayTestClient{lease: func(in *pb.LeaseInput) (*pb.LeaseOutput, error) {
		gotIn, gotHdr = in.GetLease(), in.GetHeaderJson()
		return &pb.LeaseOutput{Lease: []byte(`{"lease":[{"state":{"claimant":"check-web","resource":"gpu0","mode":"exclusive","process":{"id":4242,"started":"12345","boot":"boot-1"},"progress":"ending","holder":["pod.web"]},"stranded":"another claim holds gpu0"}],"resumed":["pod.api"],"left":[{"claimant":"check-web","holder":"pod.web","reason":"another claim holds gpu0"}]}`)}, nil
	}}
	out, err := NewInProcExecutor(client, "test").Lease(relayTestCtx(), spec.LeaseInput{"end": map[string]any{"claimant": "check-web"}})
	if err != nil {
		t.Fatalf("Lease: %v", err)
	}
	if string(gotIn) != `{"end":{"claimant":"check-web"}}` {
		t.Errorf("lease payload = %s, want the end request", gotIn)
	}
	if !strings.Contains(string(gotHdr), `"key":"host:lease"`) {
		t.Errorf("lease header = %s, want key host:lease", gotHdr)
	}
	if len(out.Lease) != 1 || out.Lease[0].State.Claimant != "check-web" || out.Lease[0].State.Progress != "ending" ||
		out.Lease[0].State.Process.Id != 4242 || out.Lease[0].Stranded != "another claim holds gpu0" ||
		len(out.Resumed) != 1 || out.Resumed[0] != "pod.api" || len(out.Left) != 1 || out.Left[0].Holder != "pod.web" || out.Left[0].Reason == "" {
		t.Errorf("decoded answer = %+v, want every field of the reply", out)
	}
}

// TestLeaseRefusesAnEmptyReplyAndAcceptsAnEmptyAnswer proves a reply with no payload at all is a
// protocol error naming the lease row, while a payload of `{}` is the answer of a call with
// nothing to report, as DESIGN writes the three lists without `!`.
func TestLeaseRefusesAnEmptyReplyAndAcceptsAnEmptyAnswer(t *testing.T) {
	ask := func(raw string) (spec.LeaseOutput, error) {
		client := relayTestClient{lease: func(*pb.LeaseInput) (*pb.LeaseOutput, error) {
			return &pb.LeaseOutput{Lease: []byte(raw)}, nil
		}}
		return NewInProcExecutor(client, "test").Lease(relayTestCtx(), spec.LeaseInput{"recover": map[string]any{}})
	}
	if _, err := ask(`{}`); err != nil {
		t.Fatalf(`{} = err %v; want an answer with nothing to report`, err)
	}
	if _, err := ask(``); err == nil || !strings.Contains(err.Error(), "lease") {
		t.Errorf("empty payload: err = %v, want an error naming the lease row", err)
	}
	if _, err := ask(`{"lease": 3}`); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("malformed payload: err = %v, want a decode error", err)
	}
}

// TestLeaseSurfacesHostDenial proves a #Error the host returns on the lease row is the call's
// error, not an empty answer: a call from any command but `charly preempt` is denied (D-ROLE-7).
func TestLeaseSurfacesHostDenial(t *testing.T) {
	client := relayTestClient{lease: func(*pb.LeaseInput) (*pb.LeaseOutput, error) {
		return nil, callerror.Errorf("denied", "only charly preempt")
	}}
	if _, err := NewInProcExecutor(client, "test").Lease(relayTestCtx(), spec.LeaseInput{"recover": map[string]any{}}); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("host denial error = %v, want the host's #Error surfaced", err)
	}
}
