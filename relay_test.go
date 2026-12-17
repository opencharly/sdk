package sdk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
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
		if key := relayKeyOf(t, in.GetHeaderJson()); key != "kind:refs" {
			t.Fatalf("call-header key = %q, want kind:refs", key)
		}
		return &pb.ResolveOutput{Resolve: []byte(`{"value":{"dir":"/cache/x"}}`)}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	in, err := NewNodeInput("web-node", testRefs(), spec.RefsDownloadInput{RepoPath: "github.com/o/r", Version: "v1"})
	if err != nil {
		t.Fatalf("NewNodeInput: %v", err)
	}
	value, err := ex.Resolve(relayTestCtx(), "kind:refs", in)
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
		t.Fatalf("identity = %q, want authored node web-node, never the registry key kind:refs", identity)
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
	for _, identity := range []spec.Ref{"kind:refs", "/tmp/derived-view", ""} {
		in := spec.NodeInput{Identity: identity, Body: body, Reference: map[string]spec.Resolved{}}
		if _, err := ex.Resolve(relayTestCtx(), "kind:refs", in); err == nil || !strings.Contains(err.Error(), "#Ref") {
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
		Config: spec.Opaque{"url": "http://127.0.0.1/"},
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

// TestCheckSurfacesHostDenial proves the helper does not treat the header key as authority: a
// denied check reply is surfaced as the row error.
func TestCheckSurfacesHostDenial(t *testing.T) {
	client := relayTestClient{check: func(*pb.CheckInput) (*pb.CheckOutput, error) {
		return &pb.CheckOutput{ErrorJson: []byte(`{"code":"denied","message":"verb:secret is not permitted for this caller"}`)}, nil
	}}
	ex := NewInProcExecutor(client, "test")
	if _, err := ex.Check(relayTestCtx(), "verb:secret", spec.CheckInput{Config: spec.Opaque{}, Venue: spec.VenueOutput{"shell": map[string]any{}, "access": []any{}}}); err == nil || !strings.Contains(err.Error(), "denied") || !strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("Check denial error = %v, want the host's denied row error surfaced", err)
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
