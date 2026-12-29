package stepkit

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/spec"
)

// TestEffectiveEnv_HostVarsOverlay / TestEffectiveEnv_NoHostVarsReturnsBase assert
// stepkit.Runner.EffectiveEnv()'s own behavior directly, zero charly coupling.

// TestEffectiveEnv_HostVarsOverlay: ${HOST:…} addresses overlay onto the active env in
// stepkit.Runner.EffectiveEnv — the single injection point that makes cross-member
// addressing work for the primary AND on:-swapped venues.
func TestEffectiveEnv_HostVarsOverlay(t *testing.T) {
	base := map[string]string{"USER": "user"}
	kr := NewRunner(RunnerConfig{
		Env:      base,
		HostVars: map[string]string{"HOST:web": "charly-web"},
	})
	env := kr.EffectiveEnv()
	if env["USER"] != "user" {
		t.Errorf("base var lost: %v", env)
	}
	if env["HOST:web"] != "charly-web" {
		t.Errorf("host var not overlaid: %v", env)
	}
	// The base env map must stay clean (copy-on-overlay).
	if _, leaked := base["HOST:web"]; leaked {
		t.Errorf("EffectiveEnv mutated the shared base Env")
	}
}

// TestEffectiveEnv_NoHostVarsReturnsBase: with no HostVars and no Scenario,
// EffectiveEnv returns the base map directly.
func TestEffectiveEnv_NoHostVarsReturnsBase(t *testing.T) {
	base := map[string]string{"USER": "user"}
	kr := NewRunner(RunnerConfig{Env: base})
	if got := kr.EffectiveEnv(); !reflect.DeepEqual(got, base) {
		t.Errorf("EffectiveEnv = %v, want the base map %v", got, base)
	}
}

// blockingExecutor blocks RunCapture until the per-probe context is cancelled for any
// command containing blockOn (simulating a wedged `podman exec` under heavy load), and
// delegates everything else to a canned response. It HONORS the passed
// ctx, so the only thing that can unblock it is the deadline RunOne gives every attempt.
type blockingExecutor struct {
	blockOn     string
	otherPrefix string
	otherStdout string
	otherExit   int
}

func (b *blockingExecutor) RunCapture(ctx context.Context, cmd string) (string, string, int, error) {
	if b.blockOn != "" && strings.Contains(cmd, b.blockOn) {
		<-ctx.Done() // wedged: only the per-probe deadline frees us
		return "", "blocked", 0, ctx.Err()
	}
	if strings.Contains(cmd, b.otherPrefix) {
		return b.otherStdout, "", b.otherExit, nil
	}
	return "", "no fake response for: " + cmd, 127, nil
}
func (b *blockingExecutor) Kind() string { return "fake" }

// commandVerbResolver is a minimal VerbResolver that dispatches a "command" Input
// straight to exec.RunCapture — mirroring what the real compiled-in `command` verb
// (candy/plugin-command) does, so the wedge occurs INSIDE RunOne's per-probe ctx-shadow
// (the actual mechanism under test), not in test-only plumbing.
type commandVerbResolver struct{ exec spec.CheckExecutor }

func (c *commandVerbResolver) RunVerb(ctx context.Context, op *spec.Step) (spec.CheckOutput, bool, error) {
	cmd, _ := op.Input.(map[string]any)["command"].(string)
	stdout, stderr, exit, err := c.exec.RunCapture(ctx, cmd)
	return spec.CheckOutput{ExitStatus: exit, Stdout: stdout, Stderr: stderr}, true, err
}

// TestRunner_AWedgedStepEndsAlone: a single wedged probe
// must be cancelled INDIVIDUALLY, at its timeout, and the pass must continue to the next
// probe instead of hanging until an outer watchdog kills the whole process. It runs through
// the REAL r.Run(ctx, checks) path, so RunOne's own deadline is what cancels the wedge.
func TestRunner_AWedgedStepEndsAlone(t *testing.T) {
	be := &blockingExecutor{blockOn: "WEDGEPROBE", otherPrefix: "echo healthy", otherStdout: "ok\n", otherExit: 0}
	r := NewRunner(RunnerConfig{
		Exec: be, Mode: spec.CheckModeLive, Env: map[string]string{},
		Verbs: &commandVerbResolver{exec: be},
	})

	checks := []spec.Step{
		{Verb: "command", Timeout: "100ms", Input: map[string]any{"command": "WEDGEPROBE check"}}, // wedges → must be cancelled at its timeout
		{Verb: "command", Input: map[string]any{"command": "echo healthy"}},                       // must still run after the wedge
	}

	done := make(chan []CheckResult, 1)
	go func() { done <- r.Run(context.Background(), checks) }()

	select {
	case results := <-done:
		if len(results) != 2 {
			t.Fatalf("want 2 results, got %d", len(results))
		}
		if results[0].Status != spec.StatusFail {
			t.Errorf("wedged probe: want spec.StatusFail (cancelled at its timeout), got %v (%s)", results[0].Status, results[0].Message)
		}
		if results[1].Status != spec.StatusPass {
			t.Errorf("probe after the wedge: want spec.StatusPass (pass continued), got %v (%s)", results[1].Status, results[1].Message)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("r.Run hung on the wedged probe — its timeout is not enforced")
	}
}

// TestRunner_MCPProvideCarriesDeclarations: NewRunner threads the deployment's
// mcp_provide declarations into the Runner and exposes them through the MCPProvide
// accessor — the carrier for the check env's mcp_provide field on VM/host venues (no
// podman-inspectable OCI label).
func TestRunner_MCPProvideCarriesDeclarations(t *testing.T) {
	decls := []spec.CandyMCPProvide{
		{Name: "charly", URL: "http://127.0.0.1:18765/mcp", Transport: "http"},
	}
	kr := NewRunner(RunnerConfig{MCPProvide: decls})
	got := kr.MCPProvide()
	if len(got) != 1 || !reflect.DeepEqual(got, decls) {
		t.Errorf("MCPProvide() = %+v, want %+v", got, decls)
	}
	// The default is empty (container venues resolve via the OCI label path).
	if empty := NewRunner(RunnerConfig{}).MCPProvide(); len(empty) != 0 {
		t.Errorf("default MCPProvide() = %+v, want empty", empty)
	}
}
