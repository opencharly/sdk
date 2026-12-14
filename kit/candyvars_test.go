package kit

import (
	"context"
	"testing"

	"github.com/opencharly/spec/spec"
)

// candyvars_test.go — a step's candy `var:` reaches the step through the plan walk.
//
// The description a step was collected from carries its candy's `var:` map
// (LabeledDescription.Vars); the walk hands that map to the step's ${NAME} substitution. Every
// test here fails when the walk drops the map: the name stays unresolved and the step skips.

// recordingVerbs records every step the walk dispatches, in order.
type recordingVerbs struct{ ops []spec.Step }

func (r *recordingVerbs) RunVerb(_ context.Context, op *spec.Step) (spec.CheckResult, bool) {
	r.ops = append(r.ops, *op)
	return spec.CheckResult{Status: StatusPass}, true
}

func (r *recordingVerbs) RunProvisionAct(context.Context, *spec.Step, string) (spec.CheckResult, bool) {
	return spec.CheckResult{}, false
}

func commandStep(text, command string) spec.Step {
	return spec.Step{Check: text, Phase: "deployment", Verb: "command", Input: map[string]any{"command": command}}
}

func commandOf(s spec.Step) any { return s.Input.(map[string]any)["command"] }

// walkCandyVars walks two candies that declare the same name with different values, and a
// deploy step whose description declares nothing.
func walkCandyVars(t *testing.T, pc *fakePlanContext) ([]StepResult, *recordingVerbs) {
	t.Helper()
	rec := &recordingVerbs{}
	pc.verbs = rec
	set := &LabelDescriptionSet{
		Candy: []LabeledDescription{
			{Origin: "candy:nodejs", Vars: map[string]string{"PNPM_VERSION": "10.33.4", "SHARED": "nodejs"}, Step: []spec.Step{
				commandStep("env", "printenv PNPM_VERSION"),
				commandStep("text", "test ${PNPM_VERSION} = 10.33.4"),
			}},
			{Origin: "candy:other", Vars: map[string]string{"SHARED": "other"}, Step: []spec.Step{
				commandStep("other", "echo ${SHARED}"),
			}},
		},
		Deploy: []LabeledDescription{{Origin: "vm:x", Step: []spec.Step{commandStep("deploy", "true")}}},
	}
	res := RunPlan(context.Background(), pc, set, false)
	if len(rec.ops) != len(res) {
		for _, r := range res {
			t.Logf("%s %q: %s %q", r.Origin, r.Text, r.Result.Status, r.Result.Message)
		}
		t.Fatalf("the walk dispatched %d of %d steps", len(rec.ops), len(res))
	}
	return res, rec
}

// TestRunPlan_CandyVarsResolveTheStepText: ${NAME} resolves from the step's own candy, so the
// step runs instead of skipping on an unresolved variable.
func TestRunPlan_CandyVarsResolveTheStepText(t *testing.T) {
	res, rec := walkCandyVars(t, &fakePlanContext{env: map[string]string{"IMAGE": "x"}})
	for _, r := range res {
		if r.Result.Status != StatusPass {
			t.Fatalf("%s %q: %s %q, want pass", r.Origin, r.Text, r.Result.Status, r.Result.Message)
		}
	}
	if got := commandOf(rec.ops[1]); got != "test 10.33.4 = 10.33.4" {
		t.Fatalf("${PNPM_VERSION} was not substituted from the candy's var: %q", got)
	}
	if got := commandOf(rec.ops[2]); got != "echo other" {
		t.Fatalf("${SHARED} was not substituted from the step's own candy: %q", got)
	}
}

// TestRunPlan_HostValueWinsOverCandyVar: the runner's resolved value wins a name the candy
// also declares.
func TestRunPlan_HostValueWinsOverCandyVar(t *testing.T) {
	pc := &fakePlanContext{env: map[string]string{"PNPM_VERSION": "host"}}
	rec := &recordingVerbs{}
	pc.verbs = rec
	set := &LabelDescriptionSet{Candy: []LabeledDescription{{
		Origin: "candy:nodejs", Vars: map[string]string{"PNPM_VERSION": "10.33.4"},
		Step: []spec.Step{commandStep("host", "test ${PNPM_VERSION} = host")},
	}}}
	RunPlan(context.Background(), pc, set, false)
	if len(rec.ops) != 1 || commandOf(rec.ops[0]) != "test host = host" {
		t.Fatalf("the candy's var overrode the runner's value: %+v", rec.ops)
	}
}

// TestRunOne_SuppliesNoCandyVars: RunOne, called outside a plan walk, has no description and
// so substitutes no candy variable.
func TestRunOne_SuppliesNoCandyVars(t *testing.T) {
	rec := &recordingVerbs{}
	pc := &fakePlanContext{env: map[string]string{}, verbs: rec}
	op := commandStep("", "echo ${PNPM_VERSION}")
	if r := RunOne(context.Background(), pc, &op); r.Status != StatusSkip {
		t.Fatalf("an unresolved name: %v %q, want StatusSkip", r.Status, r.Message)
	}
}
