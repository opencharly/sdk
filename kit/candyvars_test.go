package kit

import (
	"context"
	"testing"

	"github.com/opencharly/spec/spec"
)

// candyvars_test.go — a step's candy `var:` reaches the step through the plan walk.
//
// The description a step was collected from carries its candy's `var:` map
// (LabeledDescription.Vars); the walk hands that map to the step's ${NAME} substitution and to
// its process environment. Every test here fails when the walk drops the map: the
// substitution leaves the name unresolved (a skip) and the environment carries nothing.

// recordingVerbs records every op the walk dispatches, in order.
type recordingVerbs struct{ ops []spec.Step }

func (r *recordingVerbs) RunVerb(_ context.Context, op *spec.Step) (spec.CheckResult, bool) {
	r.ops = append(r.ops, *op)
	return spec.CheckResult{Status: StatusPass}, true
}

func (r *recordingVerbs) RunProvisionAct(context.Context, *spec.Step, string) (spec.CheckResult, bool) {
	return spec.CheckResult{}, false
}

func commandStep(text, command string) spec.Step {
	return spec.Step{Check: text, Op: spec.Step{Plugin: "command", PluginInput: map[string]any{"command": command}}}
}

// walkCandyVars walks two candies that declare the same name with different values, and a
// deploy step whose description declares nothing.
func walkCandyVars(t *testing.T, pc *fakePlanContext) ([]StepResult, []spec.Step) {
	t.Helper()
	rec := &recordingVerbs{}
	pc.verbs = rec
	set := &LabelDescriptionSet{
		Candy: []LabeledDescription{
			{Origin: "candy:nodejs", Vars: map[string]string{"PNPM_VERSION": "10.33.4", "SHARED": "nodejs"}, Plan: []spec.Step{
				commandStep("env", "printenv PNPM_VERSION"),
				commandStep("text", "test ${PNPM_VERSION} = 10.33.4"),
			}},
			{Origin: "candy:other", Vars: map[string]string{"SHARED": "other"}, Plan: []spec.Step{
				commandStep("other", "echo ${SHARED}"),
			}},
		},
		Deploy: []LabeledDescription{{Origin: "vm:x", Plan: []spec.Step{commandStep("deploy", "true")}}},
	}
	res := RunPlan(context.Background(), pc, set, false)
	if len(rec.ops) != len(res) {
		for _, r := range res {
			t.Logf("%s %q: %s %q", r.Origin, r.Text, r.Result.Status, r.Result.Message)
		}
		t.Fatalf("the walk dispatched %d of %d steps", len(rec.ops), len(res))
	}
	return res, rec.ops
}

// TestRunPlan_CandyVarsReachTheStepEnvironment: the declaring candy's values are in the step's
// process environment, and only that candy's — the other candy's value for the same name, and
// a deploy step from a description that declares nothing, see their own.
func TestRunPlan_CandyVarsReachTheStepEnvironment(t *testing.T) {
	_, ops := walkCandyVars(t, &fakePlanContext{env: map[string]string{"IMAGE": "x"}})
	if got := ops[0].Env["PNPM_VERSION"]; got != "10.33.4" {
		t.Fatalf("the candy's var did not reach its step's environment: %v", ops[0].Env)
	}
	if got := ops[0].Env["SHARED"]; got != "nodejs" {
		t.Fatalf("a step saw another candy's value for a name its own candy declares: SHARED=%q", got)
	}
	if got := ops[2].Env["SHARED"]; got != "other" {
		t.Fatalf("a step saw another candy's value for a name its own candy declares: SHARED=%q", got)
	}
	if len(ops[3].Env) != 0 {
		t.Fatalf("a step whose description declares no var: received an environment: %v", ops[3].Env)
	}
}

// TestRunPlan_CandyVarsResolveTheStepText: ${NAME} resolves from the step's own candy, so the
// step runs instead of skipping on an unresolved variable.
func TestRunPlan_CandyVarsResolveTheStepText(t *testing.T) {
	res, ops := walkCandyVars(t, &fakePlanContext{env: map[string]string{"IMAGE": "x"}})
	for _, r := range res {
		if r.Result.Status != StatusPass {
			t.Fatalf("%s %q: %s %q, want pass", r.Origin, r.Text, r.Result.Status, r.Result.Message)
		}
	}
	if got := ops[1].PluginInput["command"]; got != "test 10.33.4 = 10.33.4" {
		t.Fatalf("${PNPM_VERSION} was not substituted from the candy's var: %q", got)
	}
	if got := ops[2].PluginInput["command"]; got != "echo other" {
		t.Fatalf("${SHARED} was not substituted from the step's own candy: %q", got)
	}
}

// TestRunPlan_HostValueWinsOverCandyVar: the host's resolved value — the deployment, or the
// operator's --var — wins a name the candy also declares, in both channels; the step's own
// env: wins over both.
func TestRunPlan_HostValueWinsOverCandyVar(t *testing.T) {
	pc := &stepEnvContext{fakePlanContext: fakePlanContext{env: map[string]string{"PNPM_VERSION": "host"}}, stepEnv: map[string]string{"SHARED": "host"}}
	rec := &recordingVerbs{}
	pc.verbs = rec
	own := commandStep("own", "test ${PNPM_VERSION} = host")
	own.Env = map[string]string{"SHARED": "step"}
	set := &LabelDescriptionSet{Candy: []LabeledDescription{{
		Origin: "candy:nodejs", Vars: map[string]string{"PNPM_VERSION": "10.33.4", "SHARED": "nodejs"},
		Plan: []spec.Step{commandStep("host", "test ${PNPM_VERSION} = host"), own},
	}}}
	RunPlan(context.Background(), pc, set, false)
	if len(rec.ops) != 2 {
		t.Fatalf("the walk dispatched %d of 2 steps", len(rec.ops))
	}
	if got := rec.ops[0].PluginInput["command"]; got != "test host = host" {
		t.Fatalf("the candy's var overrode the host's value in the text: %q", got)
	}
	if got := rec.ops[0].Env["SHARED"]; got != "host" {
		t.Fatalf("the candy's var overrode the host's exported value: SHARED=%q", got)
	}
	if got := rec.ops[0].Env["PNPM_VERSION"]; got != "10.33.4" {
		t.Fatalf("a candy var the host does not export did not reach the environment: %v", rec.ops[0].Env)
	}
	if got := rec.ops[1].Env["SHARED"]; got != "step" {
		t.Fatalf("the step's own env: lost to an exported value: SHARED=%q", got)
	}
}

// TestRunOne_SuppliesNoCandyVars: RunOne, called outside a plan walk, has no description and
// so supplies no candy variables.
func TestRunOne_SuppliesNoCandyVars(t *testing.T) {
	rec := &recordingVerbs{}
	pc := &fakePlanContext{env: map[string]string{}, verbs: rec}
	op := commandStep("", "true").Op
	RunOne(context.Background(), pc, &op)
	if len(rec.ops) != 1 || len(rec.ops[0].Env) != 0 {
		t.Fatalf("RunOne exported values with no description: %+v", rec.ops)
	}
}
