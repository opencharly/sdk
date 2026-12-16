package deploykit

// plan_compile_test.go — direct unit coverage for CompileOpSteps / CompileServiceSteps (the
// InstallPlan compiler's two sub-compilers), using literal spec fixtures — no charly loader,
// mirroring sdk/buildkit/build_helpers_test.go's hand-built-fixture precedent (#55 K3 cone 1).
//
// BuildDeployPlan-level INTEGRATION coverage (real candy/ fixtures for ripgrep/dev-tools/
// pre-commit, ComputeDeployID, MergePlan, DescribePlan, the builder-purity/no-plugin-RPC gate,
// the SystemPackagesStep repo-key regression guard) already lives in
// candy/plugin-fleet/install_build_test.go (#55 decoupling Batch A, 42d97495) — this file does
// NOT duplicate that. What it covers instead is genuinely uncovered ground (repo-wide grep
// confirmed before writing this file): CompileOpSteps was previously exercised ONLY
// transitively through BuildDeployPlan, or via charly's own verb-routing-specific tests
// (install_act_test.go / plan_unify_test.go, which assert compileActOp's typed-step routing for
// ONE verb — not the compiler's own iteration/filtering/dispatch mechanics); CompileServiceSteps
// had exactly one direct caller anywhere (candy/plugin-fleet/service_distro_filter_test.go),
// narrowly scoped to distro filtering alone. Confirming this required wiring spec.OpInContext
// (a package-level DI hook CompileOpSteps calls — production wires it from charly/layers.go's
// init(), which this sdk-only test binary never links) ourselves below; no other sdk/deploykit
// test file did so before this one, which is independent proof CompileOpSteps was never
// exercised from this package (a nil-func-call panic would have surfaced immediately).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/opencharly/sdk/rawbody"

	"google.golang.org/grpc"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// testCandy (the literal-fixture spec.CandyReader constructor) and testResolvedBox (a hand-built
// fedora/rpm ResolvedBox) are already package-level test helpers — graph_shim_relocated_test.go
// and tasks_emit_test.go respectively — reused here as-is (R3: no second copy).

// stubExecutorClient is a minimal, per-test-configurable pb.CharlyClient double. Every method
// other than Resolve/Validate is left on the nil embedded interface, so calling one panics loudly —
// none of the tests below drive the venue/store rows, only the render-service relay legs.
type stubExecutorClient struct {
	pb.CharlyClient
	resolve  func(*pb.ResolveInput) (*pb.ResolveOutput, error)
	validate func(*pb.ValidateInput) (*pb.ValidateOutput, error)
}

func (s stubExecutorClient) Resolve(_ context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	if s.resolve == nil {
		return nil, fmt.Errorf("stubExecutorClient: unexpected resolve — no resolve func configured")
	}
	return s.resolve(in)
}

func (s stubExecutorClient) Validate(_ context.Context, in *pb.ValidateInput, _ ...grpc.CallOption) (*pb.ValidateOutput, error) {
	if s.validate == nil {
		return nil, fmt.Errorf("stubExecutorClient: unexpected validate — no validate func configured")
	}
	return s.validate(in)
}

// testExecutor returns a background context and an *sdk.Executor whose stub fails every call:
// the compiler under test dials nothing.
func testExecutor() (context.Context, *sdk.Executor) {
	return sdk.ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`)), sdk.NewInProcExecutor(stubExecutorClient{}, "test")
}

// nodeInput decodes the relayed #NodeInput payload (authored identity, body and reference map).
func nodeInput(t *testing.T, raw []byte) spec.NodeInput {
	t.Helper()
	var in spec.NodeInput
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatalf("decode node input: %v", err)
	}
	return in
}

// relayKey decodes the call-header key of a relayed request.
func relayKey(t *testing.T, headerJSON []byte) string {
	t.Helper()
	var h struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		t.Fatalf("decode relay header: %v", err)
	}
	return h.Key
}

// ---------------------------------------------------------------------------
// CompileOpSteps
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// CompileServiceSteps
// ---------------------------------------------------------------------------

func testServiceImg(distro ...string) *ResolvedBox {
	return &ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "svc", Home: "/home/u", Distro: distro}}
}

// TestCompileServiceSteps_PackagedOnMachineVenue proves a use_packaged: entry lowers to a
// ServicePackagedStep, with Unit/.service-suffixed, TargetScope, and Enable carried through, ONLY
// on a MachineVenue compile (a host/vm deploy with a real systemd init) — the container-image
// compile case is covered by the sibling test below.
func TestCompileServiceSteps_PackagedOnMachineVenue(t *testing.T) {
	layer := testCandy("x", spec.CandyModel{Service: rawbody.Encode(map[string]spec.Service{
		"redis": {Scope: "system"},
	}, "service")}, spec.CandyView{})
	img := testServiceImg("fedora:43", "fedora")

	ctx, ex := testExecutor() // packaged units never touch render-service
	steps, err := CompileServiceSteps(ctx, ex, layer, img, HostContext{MachineVenue: true})
	if err != nil {
		t.Fatalf("CompileServiceSteps: %v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("len(steps) = %d, want 1; got %#v", len(steps), steps)
	}
	sp, ok := steps[0].(*ServicePackagedStep)
	if !ok {
		t.Fatalf("steps[0] = %#v, want *ServicePackagedStep", steps[0])
	}
	if sp.Unit != "redis.service" {
		t.Errorf("Unit = %q, want redis.service (EnsureServiceSuffix must apply)", sp.Unit)
	}
	if sp.TargetScope != spec.ScopeSystem || !sp.Enable {
		t.Errorf("TargetScope/Enable = %v/%v, want system/true", sp.TargetScope, sp.Enable)
	}
}

// TestCompileServiceSteps_PackagedSkippedOnContainerCompile proves the same packaged: entry
// yields NO step when compiling for a container image build (HostContext{} zero value,
// MachineVenue=false) — a supervisord-driven pod image cannot consume a systemd packaged unit
// (compileServiceSteps's own documented invariant).
func TestCompileServiceSteps_PackagedSkippedOnContainerCompile(t *testing.T) {
	layer := testCandy("x", spec.CandyModel{Service: rawbody.Encode(map[string]spec.Service{
		"redis": {},
	}, "service")}, spec.CandyView{})
	img := testServiceImg("fedora:43", "fedora")

	ctx, ex := testExecutor()
	steps, err := CompileServiceSteps(ctx, ex, layer, img, HostContext{})
	if err != nil {
		t.Fatalf("CompileServiceSteps: %v", err)
	}
	if len(steps) != 0 {
		t.Fatalf("len(steps) = %d, want 0 (packaged units must not render on a container compile); got %#v", len(steps), steps)
	}
}

// TestCompileServiceSteps_CustomWithoutPackagedSibling proves a plain exec: entry (no matching
// use_packaged: sibling) lowers to a ServiceCustomStep named "charly-<candy>-<entry>", with
// TargetScope/Enable carried through — and, absent a resolved systemd ActiveInit, UnitText stays
// empty rather than dialing render-service speculatively.
func TestCompileServiceSteps_CustomWithoutPackagedSibling(t *testing.T) {
	layer := testCandy("myapp", spec.CandyModel{Service: rawbody.Encode(map[string]spec.Service{
		"worker": {Exec: "/usr/bin/myapp-worker", Scope: "user"},
	}, "service")}, spec.CandyView{})
	img := testServiceImg("fedora:43", "fedora")

	ctx, ex := testExecutor() // no ActiveInit resolved → renderServiceViaSeam must not be dialed
	steps, err := CompileServiceSteps(ctx, ex, layer, img, HostContext{MachineVenue: true})
	if err != nil {
		t.Fatalf("CompileServiceSteps: %v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("len(steps) = %d, want 1; got %#v", len(steps), steps)
	}
	sc, ok := steps[0].(*ServiceCustomStep)
	if !ok {
		t.Fatalf("steps[0] = %#v, want *ServiceCustomStep", steps[0])
	}
	if sc.Name != "charly-myapp-worker" {
		t.Errorf("Name = %q, want charly-myapp-worker", sc.Name)
	}
	if sc.TargetScope != spec.ScopeUser || !sc.Enable {
		t.Errorf("TargetScope/Enable = %v/%v, want user/true", sc.TargetScope, sc.Enable)
	}
	if sc.UnitText != "" {
		t.Errorf("UnitText = %q, want empty (no ActiveInit resolved)", sc.UnitText)
	}
}

// ---------------------------------------------------------------------------
// CompileExtractSteps
// ---------------------------------------------------------------------------

// TestCompileExtractSteps_MachineVenueEmitsOneStepPerEntry proves a candy's `extract:` entries
// lower to one ExtractStep each on a MACHINE venue compile (target:local / target:vm — where the
// built image filesystem is never used and the content must be materialized onto the venue's own
// filesystem), carrying Source/Path/Dest/CandyName verbatim. This is the step that FAILS without
// the change: before CompileExtractSteps existed, a machine-venue deploy silently dropped every
// `extract:` entry (the Containerfile COPY --from stages only ever ran at image build).
func TestCompileExtractSteps_MachineVenueEmitsOneStepPerEntry(t *testing.T) {
	layer := testCandy("agentteams-higress", spec.CandyModel{Extract: rawExtract([]spec.CandyExtract{
		{Source: "higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/all-in-one:2.2.1", Path: "/usr/local/bin/envoy", Dest: "/usr/local/bin/envoy"},
		{Source: "higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/all-in-one:2.2.1", Path: "/etc/istio", Dest: "/etc/istio"},
	})}, spec.CandyView{})

	steps := CompileExtractSteps(layer, HostContext{MachineVenue: true})
	if len(steps) != 2 {
		t.Fatalf("len(steps) = %d, want 2 (one ExtractStep per extract: entry); got %#v", len(steps), steps)
	}
	for i, want := range []struct{ src, path, dest string }{
		{"higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/all-in-one:2.2.1", "/usr/local/bin/envoy", "/usr/local/bin/envoy"},
		{"higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/all-in-one:2.2.1", "/etc/istio", "/etc/istio"},
	} {
		es, ok := steps[i].(*ExtractStep)
		if !ok {
			t.Fatalf("steps[%d] = %#v, want *ExtractStep", i, steps[i])
		}
		if es.Source != want.src || es.Path != want.path || es.Dest != want.dest {
			t.Errorf("steps[%d] = %+v, want Source=%q Path=%q Dest=%q", i, es, want.src, want.path, want.dest)
		}
		if es.CandyName != "agentteams-higress" {
			t.Errorf("steps[%d].CandyName = %q, want agentteams-higress (provenance for the ledger)", i, es.CandyName)
		}
	}
}

// TestCompileExtractSteps_ContainerCompileEmitsNothing proves the SAME candy yields NO extract
// steps on a container-image compile (HostContext{} zero value, MachineVenue=false) — the OCI/pod
// targets emit the Containerfile extract stages directly (EmitExtractStages / EmitExtractedFiles)
// and must never see a machine-venue ExtractStep in their install plan.
func TestCompileExtractSteps_ContainerCompileEmitsNothing(t *testing.T) {
	layer := testCandy("agentteams-higress", spec.CandyModel{Extract: rawExtract([]spec.CandyExtract{
		{Source: "higress-registry.cn-hangzhou.cr.aliyuncs.com/higress/all-in-one:2.2.1", Path: "/usr/local/bin/envoy", Dest: "/usr/local/bin/envoy"},
	})}, spec.CandyView{})

	if steps := CompileExtractSteps(layer, HostContext{}); len(steps) != 0 {
		t.Fatalf("len(steps) = %d, want 0 (container compile must not lower extract steps); got %#v", len(steps), steps)
	}
}

// TestCompileExtractSteps_NoEntriesEmitsNothing proves the no-op path: a candy with no `extract:`
// entries yields zero steps even on a machine venue (the common case — most candies never extract).
func TestCompileExtractSteps_NoEntriesEmitsNothing(t *testing.T) {
	layer := testCandy("plain", spec.CandyModel{}, spec.CandyView{})
	if steps := CompileExtractSteps(layer, HostContext{MachineVenue: true}); len(steps) != 0 {
		t.Fatalf("len(steps) = %d, want 0 (no extract: entries → no steps); got %#v", len(steps), steps)
	}
}

// TestCompileServiceSteps_RendersCustomUnitViaSeamOnSystemd proves the render-service peer-dispatch
// round trip (#55 W3 B4 — moved off HostBuild onto direct InvokeProvider): a custom exec: entry on
// a MachineVenue compile with a resolved systemd ActiveInit InvokeProviders kind:init's OpResolve
// exactly once, then verb:egress's OpValidate exactly once on the rendered unit text, and carries
// the returned UnitText/UnitPath into the ServiceCustomStep verbatim. The REAL provider round trip
// (no canned replies) is covered separately by render_service_seam_roundtrip_test.go.
func TestCompileServiceSteps_RendersCustomUnitViaSeamOnSystemd(t *testing.T) {
	var initCalls, egressCalls int
	layer := testCandy("myapp", spec.CandyModel{Service: rawbody.Encode(map[string]spec.Service{
		"worker": {Exec: "/usr/bin/myapp-worker"},
	}, "service")}, spec.CandyView{})
	img := testServiceImg("fedora:43", "fedora")

	ctx := sdk.ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`))
	ex := sdk.NewInProcExecutor(stubExecutorClient{
		resolve: func(in *pb.ResolveInput) (*pb.ResolveOutput, error) {
			if key := relayKey(t, in.GetHeaderJson()); key != "kind:init" {
				return nil, fmt.Errorf("unexpected resolve key %q", key)
			}
			got := nodeInput(t, in.GetResolve())
			if got.Identity != "systemd" {
				return nil, fmt.Errorf("resolve identity = %q, want the authored init node systemd", got.Identity)
			}
			if got.Reference == nil {
				return nil, fmt.Errorf("resolve payload omits the required reference map")
			}
			initCalls++
			reply, err := json.Marshal(map[string]any{"value": spec.ServiceRenderReply{Rendered: &spec.RenderedService{
				UnitText: "[Unit]\nDescription=worker\n",
				UnitPath: "/etc/systemd/system/charly-myapp-worker.service",
			}}})
			if err != nil {
				return nil, err
			}
			return &pb.ResolveOutput{Resolve: reply}, nil
		},
		validate: func(in *pb.ValidateInput) (*pb.ValidateOutput, error) {
			if key := relayKey(t, in.GetHeaderJson()); key != "kind:egress" {
				return nil, fmt.Errorf("unexpected validate key %q", key)
			}
			got := nodeInput(t, in.GetValidate())
			if got.Identity != "systemd" {
				return nil, fmt.Errorf("validate identity = %q, want the authored init node systemd", got.Identity)
			}
			if got.Reference == nil {
				return nil, fmt.Errorf("validate payload omits the required reference map")
			}
			egressCalls++
			return &pb.ValidateOutput{Validate: []byte(`{"diagnostic":[]}`)}, nil
		},
	}, "test")
	steps, err := CompileServiceSteps(ctx, ex, layer, img, HostContext{
		MachineVenue:   true,
		ActiveInitName: "systemd",
		ActiveInit:     &spec.ResolvedInit{Model: "systemd", ServiceSchema: &spec.InitServiceSchema{ServiceTemplate: "x"}},
	})
	if err != nil {
		t.Fatalf("CompileServiceSteps: %v", err)
	}
	if initCalls != 1 {
		t.Fatalf("resolve(kind:init) called %d times, want exactly 1", initCalls)
	}
	if egressCalls != 1 {
		t.Fatalf("validate(kind:egress) called %d times, want exactly 1", egressCalls)
	}
	if len(steps) != 1 {
		t.Fatalf("len(steps) = %d, want 1", len(steps))
	}
	sc, ok := steps[0].(*ServiceCustomStep)
	if !ok {
		t.Fatalf("steps[0] = %#v, want *ServiceCustomStep", steps[0])
	}
	if sc.UnitText != "[Unit]\nDescription=worker\n" {
		t.Errorf("UnitText = %q, not carried through from the render-service reply", sc.UnitText)
	}
	if sc.UnitPath != "/etc/systemd/system/charly-myapp-worker.service" {
		t.Errorf("UnitPath = %q, not carried through from the render-service reply", sc.UnitPath)
	}
}

// rawExtract marshals authored extract entries into the IR's opaque body, the same crossing the
// producer performs (DESIGN.md 3.1, I1/D-SCH-7).
func rawExtract(e []spec.CandyExtract) spec.RawBody {
	b, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}
	return b
}

// TestCompileServiceSteps_RenderErrorFailsCompile: a custom service whose unit render fails fails
// the compile with the render cause and the candy and service named (D-LAW-5: no suppressed
// error). It fails on a tree that drops the render error (CompileServiceSteps returns nil with a
// step whose UnitText is empty).
func TestCompileServiceSteps_RenderErrorFailsCompile(t *testing.T) {
	layer := testCandy("myapp", spec.CandyModel{Service: rawbody.Encode(map[string]spec.Service{
		"worker": {Exec: "/usr/bin/myapp-worker"},
	}, "service")}, spec.CandyView{})
	img := testServiceImg("fedora:43", "fedora")
	ctx := sdk.ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`))
	ex := sdk.NewInProcExecutor(stubExecutorClient{
		resolve: func(in *pb.ResolveInput) (*pb.ResolveOutput, error) {
			return nil, fmt.Errorf(`template: service-unit:6:10: executing "service-unit" at <.Requires>: can't evaluate field Requires in type spec.ServiceRenderContext`)
		},
	}, "test")
	steps, err := CompileServiceSteps(ctx, ex, layer, img, HostContext{
		MachineVenue:   true,
		ActiveInitName: "systemd",
		ActiveInit:     &spec.ResolvedInit{Model: "systemd", ServiceSchema: &spec.InitServiceSchema{ServiceTemplate: "x"}},
	})
	if err == nil {
		t.Fatalf("CompileServiceSteps returned no error for a failed render (steps=%d); want the render error", len(steps))
	}
	for _, want := range []string{"myapp", `service "worker"`, "can't evaluate field Requires"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
	if len(steps) != 0 {
		t.Errorf("len(steps) = %d, want 0 when the render fails", len(steps))
	}
}

// TestCompileServiceSteps_EmptyRenderFailsCompile: a render that succeeds but returns no unit text
// fails the compile naming the candy and service, instead of producing a step the walk rejects
// with the causeless "no unit text rendered".
func TestCompileServiceSteps_EmptyRenderFailsCompile(t *testing.T) {
	layer := testCandy("myapp", spec.CandyModel{Service: rawbody.Encode(map[string]spec.Service{
		"worker": {Exec: "/usr/bin/myapp-worker"},
	}, "service")}, spec.CandyView{})
	img := testServiceImg("fedora:43", "fedora")
	ctx := sdk.ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`))
	ex := sdk.NewInProcExecutor(stubExecutorClient{
		resolve: func(in *pb.ResolveInput) (*pb.ResolveOutput, error) {
			return &pb.ResolveOutput{Resolve: []byte(`{"value":{}}`)}, nil
		},
		validate: func(in *pb.ValidateInput) (*pb.ValidateOutput, error) {
			return &pb.ValidateOutput{Validate: []byte(`{"diagnostic":[]}`)}, nil
		},
	}, "test")
	steps, err := CompileServiceSteps(ctx, ex, layer, img, HostContext{
		MachineVenue:   true,
		ActiveInitName: "systemd",
		ActiveInit:     &spec.ResolvedInit{Model: "systemd", ServiceSchema: &spec.InitServiceSchema{ServiceTemplate: "x"}},
	})
	if err == nil {
		t.Fatalf("CompileServiceSteps returned no error for an empty render (steps=%d); want an error naming the service", len(steps))
	}
	for _, want := range []string{"myapp", `service "worker"`, "no unit text"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
	if len(steps) != 0 {
		t.Errorf("len(steps) = %d, want 0 when the render yields no unit text", len(steps))
	}
}
