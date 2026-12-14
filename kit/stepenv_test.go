package kit

import (
	"context"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// stepenv_test.go — the DATA channel's coverage.
//
// Every test here fails without the change: the context implements the optional
// StepEnvExporter seam, and the walk must carry the host's values into the op the verb
// receives — a value that is DATA must arrive INTACT (the shell never re-parses the
// result of an expansion), and a name the shell cannot export must be DISCLOSED rather
// than dropped in silence (a value that vanishes silently reads exactly like a host that
// never supplied it).

// stepEnvContext is a PlanContext that ALSO implements the optional StepEnvExporter seam —
// the shape a host that wants a step to SEE values (not interpolate them) has.
type stepEnvContext struct {
	fakePlanContext
	stepEnv map[string]string
}

func (c *stepEnvContext) StepEnv() map[string]string { return c.stepEnv }

// stepEnvVerb is a context + verb that record the op the verb received.
func stepEnvVerb(t *testing.T, exported map[string]string) (*stepEnvContext, *fakeVerbResolver) {
	t.Helper()
	vr := &fakeVerbResolver{known: true, result: spec.CheckResult{Status: StatusPass}}
	pc := &stepEnvContext{stepEnv: exported}
	pc.verbs = vr
	return pc, vr
}

// TestRunOne_StepEnvReachesTheStepAsData: a value carrying shell metacharacters reaches
// the step's environment INTACT. The text channel would have made it SOURCE (the shell
// re-parses a substituted value); the environment is DATA, so the value arrives as one
// word, unexpanded and unquoted.
func TestRunOne_StepEnvReachesTheStepAsData(t *testing.T) {
	const evil = "$(touch /tmp/marker) a b;c * ${HOME}"
	pc, vr := stepEnvVerb(t, map[string]string{"EVIL": evil})
	if r := RunOne(context.Background(), pc, pluginOp()); r.Status != StatusPass {
		t.Fatalf("run → %v %q, want StatusPass", r.Status, r.Message)
	}
	if vr.lastOp == nil {
		t.Fatal("the verb received no op")
	}
	got, ok := vr.lastEnv["EVIL"]
	if !ok {
		t.Fatalf("the exported value did not reach the step's env: %v", vr.lastEnv)
	}
	if got != evil {
		t.Fatalf("the exported value was rewritten: got %q, want %q", got, evil)
	}
}

// TestRunOne_StepEnvReachesALowercaseName: the expander's grammar is upper-case-initial, so
// a lowercase name is unreachable through the TEXT channel — the value vanished. The data
// channel carries ANY name, because a name is a name, not a pattern.
func TestRunOne_StepEnvReachesALowercaseName(t *testing.T) {
	pc, vr := stepEnvVerb(t, map[string]string{"lower": "v"})
	RunOne(context.Background(), pc, pluginOp())
	if got := vr.lastEnv["lower"]; got != "v" {
		t.Fatalf("the lowercase name did not reach the step's env: %v", vr.lastEnv)
	}
}

// TestRunOne_StepEnvRejectsANonIdentifierNameAndSaysSo: `export HOST_PORT:6379='v'` is a
// shell SYNTAX ERROR that would fail the whole step, so the name is not exported — and it
// is DISCLOSED, because a value that vanishes silently reads exactly like a host that
// never supplied it.
func TestRunOne_StepEnvRejectsANonIdentifierNameAndSaysSo(t *testing.T) {
	pc, vr := stepEnvVerb(t, map[string]string{"HOST_PORT:6379": "16379"})
	r := RunOne(context.Background(), pc, pluginOp())
	if _, ok := vr.lastEnv["HOST_PORT:6379"]; ok {
		t.Fatalf("a name the shell cannot export was exported: %v", vr.lastEnv)
	}
	if !strings.Contains(r.Message, "HOST_PORT:6379") {
		t.Fatalf("the rejected name was not disclosed: %q", r.Message)
	}
	if r.Status != StatusPass {
		t.Fatalf("the rejection changed the verdict: %v %q", r.Status, r.Message)
	}
}

// TestRunOne_NoStepEnvExporterExportsNothing: a host that does not implement the optional
// seam exports no values of its own.
func TestRunOne_NoStepEnvExporterExportsNothing(t *testing.T) {
	pc := &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{known: true, result: spec.CheckResult{Status: StatusPass}}}
	vr := pc.verbs.(*fakeVerbResolver)
	RunOne(context.Background(), pc, pluginOp())
	if len(vr.lastEnv) != 0 {
		t.Fatalf("a host without the seam got an environment: %v", vr.lastEnv)
	}
}

// TestExportableEnv: a name the shell cannot export is left out and named.
func TestExportableEnv(t *testing.T) {
	got, rejected := ExportableEnv(map[string]string{"HOST_PORT:6379": "1", "ok_name": "2", "1bad": "3"})
	if len(got) != 1 || got["ok_name"] != "2" {
		t.Fatalf("exportable = %v, want only ok_name", got)
	}
	if len(rejected) != 2 || rejected[0] != "1bad" || rejected[1] != "HOST_PORT:6379" {
		t.Fatalf("rejected = %v, want the two invalid names, sorted", rejected)
	}
}
