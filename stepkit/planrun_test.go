package stepkit

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/spec"
)

// fakeVerbResolver returns a canned result for every verb, recording the last op it saw
// (both the resolved verb word and the full *spec.Step, e.g. for asserting Origin-stamping or
// post-expansion PluginInput values).
//
// delay makes the verb take that long BEFORE it returns its canned result. It models the
// in-process verb that runs PAST its attempt's ceiling: the context is cancelled while the
// verb keeps working, and the verb returns whatever it computed — the shape that made a
// deadline-killed step report PASS.
type fakeVerbResolver struct {
	result   spec.CheckOutput
	known    bool
	lastVerb string
	lastOp   *spec.Step
	delay    time.Duration
}

func (f *fakeVerbResolver) RunVerb(_ context.Context, op *spec.Step) (spec.CheckOutput, bool, error) {
	f.lastVerb = VerbOf(op)
	f.lastOp = op
	time.Sleep(f.delay)
	return f.result, f.known, nil
}

// fakeVenue answers every command with "acted", after delay.
type fakeVenue struct{ delay time.Duration }

func (v fakeVenue) RunCapture(context.Context, string) (string, string, int, error) {
	time.Sleep(v.delay)
	return "acted", "", 0, nil
}

func (fakeVenue) Kind() string { return "container" }

// Exec is the fake's venue, as slow as its verb resolver.
func (c *fakePlanContext) Exec() spec.CheckExecutor {
	v := fakeVenue{}
	if r, ok := c.verbs.(*fakeVerbResolver); ok {
		v.delay = r.delay
	}
	return v
}

// fakePlanContext is a minimal PlanContext for exercising the walk without a host Runner.
type fakePlanContext struct {
	mode       spec.CheckRunMode
	verifyOnly bool
	bedActions bool
	skipRun    bool
	env        map[string]string
	verbs      VerbResolver
	grader     StepGrader
	scenario   *ScenarioContext
	// classify is the host's answer to ClassifyUnresolved; nil ⇒ UnresolvedConditional, the
	// behaviour of a host that installs no classifier.
	classify func(op *spec.Step, name string) UnresolvedClass
	// neverHang is the per-attempt ceiling this context hands out; zero ⇒ the one-second
	// default. A test that needs the ceiling to FIRE sets it short and lets its verb overrun.
	neverHang time.Duration
}

func (c *fakePlanContext) ClassifyUnresolved(op *spec.Step, name string) UnresolvedClass {
	if c.classify == nil {
		return UnresolvedConditional
	}
	return c.classify(op, name)
}

func (c *fakePlanContext) Mode() spec.CheckRunMode         { return c.mode }
func (c *fakePlanContext) VerifyOnly() bool                { return c.verifyOnly }
func (c *fakePlanContext) BedActions() bool                { return c.bedActions }
func (c *fakePlanContext) SkipDeterministicRun() bool      { return c.skipRun }
func (c *fakePlanContext) EffectiveEnv() map[string]string { return c.env }
func (c *fakePlanContext) ProbeNeverHang(*spec.Step) time.Duration {
	if c.neverHang > 0 {
		return c.neverHang
	}
	return time.Second
}
func (c *fakePlanContext) SwapVenue(*spec.Step) (func(), string) { return nil, "" }
func (c *fakePlanContext) Scenario() *ScenarioContext            { return c.scenario }
func (c *fakePlanContext) SetScenario(sc *ScenarioContext)       { c.scenario = sc }
func (c *fakePlanContext) Verbs() VerbResolver                   { return c.verbs }
func (c *fakePlanContext) Grader() StepGrader                    { return c.grader }

func pluginOp() *spec.Step { return &spec.Step{Verb: "http", Input: map[string]any{"http": "x"}} }

// runOp is a run step: it acts on its venue.
func runOp() *spec.Step { return &spec.Step{Run: "act", Command: "true"} }

func TestRunOne_UnknownVerbSkips(t *testing.T) {
	pc := &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{known: false}}
	if r := RunOne(context.Background(), pc, pluginOp()); r.Status != spec.StatusSkip {
		t.Fatalf("unknown verb → %v %q, want spec.StatusSkip", r.Status, r.Message)
	}
}

// deadVarOp builds an op whose `http` field references ${name}, with name absent from the env —
// i.e. expansion cannot resolve it.
func deadVarOp(name string, do spec.DoMode) *spec.Step {
	op := pluginOp()
	if do == spec.DoAct {
		op = runOp()
	} else {
		op.Check = "assert"
	}
	if op.Run != "" {
		op.Command = "curl http://${" + name + "}/x"
	} else {
		op.Input = map[string]any{"http": "http://${" + name + "}/x"}
	}
	return op
}

// TestRunOne_DeadAssertionFailsNotSkips is the regression guard for a dead assertion: an
// unresolved name the HOST says no mode or scope can supply, on an ASSERT-ONLY step, is an
// authoring error and must FAIL. Delivering it as a skip is how a plan that quietly stopped
// asserting keeps reading green — and it is the exact case the issue measured (`CANDY_DIR`, a
// candy var that a `check:`'s env can never carry by construction).
func TestRunOne_DeadAssertionFailsNotSkips(t *testing.T) {
	pc := &fakePlanContext{
		env:      map[string]string{},
		verbs:    &fakeVerbResolver{},
		classify: func(*spec.Step, string) UnresolvedClass { return UnresolvedUnknown },
	}
	r := RunOne(context.Background(), pc, deadVarOp("CANDY_DIR", spec.DoAssert))
	if r.Status != spec.StatusFail {
		t.Fatalf("a dead assertion on an assert-only step → %v %q, want spec.StatusFail", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "CANDY_DIR") {
		t.Errorf("the failure must NAME the unresolvable variable; got %q", r.Message)
	}
}

// TestRunOne_NoClassifierIsBehaviourPreserving pins the property that lets this land as a
// PRODUCER without changing anyone's verdicts: a host that never installs a classifier keeps
// exactly the behaviour of a runner that has no classifier. Without this test that claim is an assertion about a
// default, which is the kind of thing a reviewer should not have to take on faith — and no bed in
// the org can demonstrate it, because a bed runs through a runner that has not opted in.
func TestRunOne_NoClassifierIsBehaviourPreserving(t *testing.T) {
	pc := &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{}} // no classifier
	r := RunOne(context.Background(), pc, deadVarOp("CANDY_DIR", spec.DoAssert))
	if r.Status != spec.StatusSkip {
		t.Fatalf("with no classifier installed the verdict must be unchanged → %v %q, want spec.StatusSkip", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "CANDY_DIR") {
		t.Errorf("the skip must still name the unresolved variable; got %q", r.Message)
	}
	// The same op WITH a classifier that says the name can never resolve is the NEW behaviour.
	pc.classify = func(*spec.Step, string) UnresolvedClass { return UnresolvedUnknown }
	if r2 := RunOne(context.Background(), pc, deadVarOp("CANDY_DIR", spec.DoAssert)); r2.Status != spec.StatusFail {
		t.Fatalf("opt-in must change the verdict → %v %q, want spec.StatusFail", r2.Status, r2.Message)
	}
}

// TestRunOne_ConditionalUnresolvedStillSkips is the other half of the contract: a name the host
// CAN supply in another mode or scope (a deploy-only var under build scope, an unmounted volume)
// keeps skipping. Without this, the fix would have been "fail on any unresolvable var", which
// would turn every legitimately-inapplicable step red.
func TestRunOne_ConditionalUnresolvedStillSkips(t *testing.T) {
	pc := &fakePlanContext{
		env:      map[string]string{},
		verbs:    &fakeVerbResolver{},
		classify: func(*spec.Step, string) UnresolvedClass { return UnresolvedConditional },
	}
	if r := RunOne(context.Background(), pc, deadVarOp("DEPLOY_ONLY", spec.DoAssert)); r.Status != spec.StatusSkip {
		t.Fatalf("a var the host can supply elsewhere → %v %q, want spec.StatusSkip", r.Status, r.Message)
	}
}

// TestRunOne_UnknownUnresolvedOnMutatingStepStillSkips: even a name nothing declares stays a skip
// on a MUTATING step, whose scope may legitimately supply it. The assert-only restriction is what
// makes the classification decidable rather than a guess.
func TestRunOne_UnknownUnresolvedOnMutatingStepStillSkips(t *testing.T) {
	pc := &fakePlanContext{
		env:      map[string]string{},
		verbs:    &fakeVerbResolver{},
		classify: func(*spec.Step, string) UnresolvedClass { return UnresolvedUnknown },
	}
	if r := RunOne(context.Background(), pc, deadVarOp("CANDY_DIR", spec.DoAct)); r.Status != spec.StatusSkip {
		t.Fatalf("a mutating step → %v %q, want spec.StatusSkip", r.Status, r.Message)
	}
}

// TestRunOne_HostVarStillFailsUnchanged pins that the ${HOST:…} arm — peer unreachable — is
// untouched by the new classification and is still decided FIRST.
func TestRunOne_HostVarStillFailsUnchanged(t *testing.T) {
	pc := &fakePlanContext{
		env:      map[string]string{},
		verbs:    &fakeVerbResolver{},
		classify: func(*spec.Step, string) UnresolvedClass { return UnresolvedConditional },
	}
	r := RunOne(context.Background(), pc, deadVarOp(HostVar+":peer", spec.DoAssert))
	if r.Status != spec.StatusFail || !strings.Contains(r.Message, "peer unreachable") {
		t.Fatalf("an unresolved ${HOST:…} → %v %q, want spec.StatusFail naming the unreachable peer", r.Status, r.Message)
	}
}

func TestRunOne_DispatchPass(t *testing.T) {
	vr := &fakeVerbResolver{result: spec.CheckOutput{Stdout: "ok"}, known: true}
	pc := &fakePlanContext{env: map[string]string{}, verbs: vr}
	r := RunOne(context.Background(), pc, pluginOp())
	if r.Status != spec.StatusPass {
		t.Fatalf("dispatch → %v, want spec.StatusPass", r.Status)
	}
	if vr.lastVerb != "http" {
		t.Fatalf("resolver saw verb %q, want http", vr.lastVerb)
	}
	if r.Verb != "http" || r.Step == nil {
		t.Fatalf("result not stamped with Step+Verb: %+v", r)
	}
}

func TestRunOne_ActDispatch(t *testing.T) {
	vr := &fakeVerbResolver{known: true, result: spec.CheckOutput{}}
	pc := &fakePlanContext{env: map[string]string{}, verbs: vr}
	r := RunOne(context.Background(), pc, runOp())
	if r.Status != spec.StatusPass || r.Message != "acted" {
		t.Fatalf("do:act → %v %q, want the venue's result", r.Status, r.Message)
	}
}

// TestRunOne_NeverHangKillFailsTheStep is the regression guard for a killed attempt reporting PASS: a
// step whose attempt was KILLED by its own per-attempt ceiling must not report the verdict
// the verb happened to return.
//
// The mechanism: the dispatch bounds each attempt with a never-hang deadline, and a verb
// that overruns it has its context cancelled while it keeps working. An in-process verb
// then returns whatever it computed — for the `task:` hop, a nested walk cut short with no
// completed step, whose aggregate branch ("ran 1 task(s), 0 step(s) failed") reports PASS
// over a nested run that never produced its evidence. The step read green, the gate read
// green, and the missing evidence was invisible in a 30-step report.
//
// So the deadline DECIDES the verdict: an attempt that was killed did not pass.
func TestRunOne_NeverHangKillFailsTheStep(t *testing.T) {
	pc := &fakePlanContext{
		env:       map[string]string{},
		neverHang: 30 * time.Millisecond,
		verbs: &fakeVerbResolver{
			known:  true,
			result: spec.CheckOutput{Stdout: "ok"},
			delay:  300 * time.Millisecond, // overruns the ceiling above
		},
	}
	r := RunOne(context.Background(), pc, pluginOp())
	if r.Status != spec.StatusFail {
		t.Fatalf("a step killed by its own ceiling → %v %q, want spec.StatusFail", r.Status, r.Message)
	}
	if !r.DeadlineExceeded {
		t.Errorf("the kill must be flagged as the attempt's own deadline (it is not a retryable infra interruption)")
	}
	// NAME the bound: "process terminated by signal (signal: killed)" describes the MECHANISM
	// of death and not its cause, so the reader goes looking for a bug in their own command.
	if !strings.Contains(r.Message, "never-hang bound of 30ms") {
		t.Errorf("the failure must NAME the bound that fired; got %q", r.Message)
	}
}

// TestRunOne_InsideTheCeilingStillPasses is the control arm: the same machinery, a verb
// that finishes INSIDE its ceiling, still reports pass. Without this the fix would be
// "fail on every step" — a gate that is red is at least honest, but a gate that is red
// for the wrong reason is not a fix.
func TestRunOne_InsideTheCeilingStillPasses(t *testing.T) {
	pc := &fakePlanContext{
		env:       map[string]string{},
		neverHang: 2 * time.Second,
		verbs: &fakeVerbResolver{
			known:  true,
			result: spec.CheckOutput{Stdout: "ok"},
			delay:  5 * time.Millisecond,
		},
	}
	r := RunOne(context.Background(), pc, pluginOp())
	if r.Status != spec.StatusPass {
		t.Fatalf("a step that finished inside its ceiling → %v %q, want spec.StatusPass", r.Status, r.Message)
	}
	if r.DeadlineExceeded {
		t.Errorf("a step that finished inside its ceiling must not carry the deadline flag")
	}
}

// TestRunOne_ActNeverHangKillFailsTheStep covers the SIBLING surface of the same
// mechanism: the act branch used to RETURN its result before the deadline check
// ran, so a provision act killed by its own ceiling reported whatever it returned and
// carried no kill annotation at all. One mechanism, one verdict.
func TestRunOne_ActNeverHangKillFailsTheStep(t *testing.T) {
	pc := &fakePlanContext{
		env:       map[string]string{},
		neverHang: 30 * time.Millisecond,
		verbs: &fakeVerbResolver{
			known:  true,
			result: spec.CheckOutput{},
			delay:  300 * time.Millisecond,
		},
	}
	r := RunOne(context.Background(), pc, runOp())
	if r.Status != spec.StatusFail {
		t.Fatalf("a provision act killed by its own ceiling → %v %q, want spec.StatusFail", r.Status, r.Message)
	}
	if !r.DeadlineExceeded {
		t.Errorf("the act's kill must be flagged as the attempt's own deadline")
	}
	if !strings.Contains(r.Message, "never-hang bound of 30ms") {
		t.Errorf("the failure must NAME the bound that fired; got %q", r.Message)
	}
}

// TestRunOne_ActInsideTheCeilingStillPasses is the act control arm.
func TestRunOne_ActInsideTheCeilingStillPasses(t *testing.T) {
	pc := &fakePlanContext{
		env:       map[string]string{},
		neverHang: 2 * time.Second,
		verbs: &fakeVerbResolver{
			known:  true,
			result: spec.CheckOutput{},
			delay:  5 * time.Millisecond,
		},
	}
	r := RunOne(context.Background(), pc, runOp())
	if r.Status != spec.StatusPass || r.Message != "acted" {
		t.Fatalf("a provision act that finished inside its ceiling → %v %q, want the act's own pass", r.Status, r.Message)
	}
}

// TestRunPlan_NeverHangKillFailsTheStep proves it at the boundary a reader actually sees:
// the plan walk's per-step result. The defect's report was a 30-step plan that read green
// while a step had produced no evidence — so the step result, not the internal flag, is
// what has to change.
func TestRunPlan_NeverHangKillFailsTheStep(t *testing.T) {
	pc := &fakePlanContext{
		env:       map[string]string{},
		neverHang: 30 * time.Millisecond,
		verbs: &fakeVerbResolver{
			known:  true,
			result: spec.CheckOutput{Stdout: "ok"},
			delay:  300 * time.Millisecond,
		},
	}
	set := &spec.LabelDescriptionSet{Candy: []spec.LabeledDescription{{
		Origin: "candy:x",
		Step:   []spec.Step{{Check: "verify it", Verb: "http", Input: map[string]any{"http": "x"}}},
	}}}
	out := RunPlan(context.Background(), pc, set, false)
	if len(out) != 1 {
		t.Fatalf("RunPlan → %d results, want 1", len(out))
	}
	if out[0].Result.Status != spec.StatusFail {
		t.Fatalf("a plan step killed by its own ceiling → %v %q, want spec.StatusFail", out[0].Result.Status, out[0].Result.Message)
	}
}

// stubGrader records the request it was handed.
type stubGrader struct{ got GraderRequest }

func (g *stubGrader) Grade(_ context.Context, req GraderRequest) CheckResult {
	g.got = req
	return CheckResult{CheckResult: spec.CheckResult{Status: spec.StatusPass, Message: "graded"}}
}

func TestRunPlan_VerifyOnlySkipsMutating(t *testing.T) {
	vr := &fakeVerbResolver{known: true, result: spec.CheckOutput{}}
	pc := &fakePlanContext{env: map[string]string{}, verifyOnly: true, verbs: vr}
	set := &spec.LabelDescriptionSet{Candy: []spec.LabeledDescription{{
		Origin: "candy:x",
		Step: []spec.Step{
			{Run: "install it", Command: "true"},                                   // mutating → skipped
			{Check: "verify it", Verb: "http", Input: map[string]any{"http": "x"}}, // verify → runs
		},
	}}}
	out := RunPlan(context.Background(), pc, set, false)
	if len(out) != 2 {
		t.Fatalf("RunPlan → %d results, want 2", len(out))
	}
	if out[0].Result.Status != spec.StatusSkip {
		t.Errorf("verify-only run: step → %v, want spec.StatusSkip", out[0].Result.Status)
	}
	if out[1].Result.Status != spec.StatusPass {
		t.Errorf("check: step → %v, want spec.StatusPass", out[1].Result.Status)
	}
}

// A bed's actions are `run:` steps (D-VERB-1). In a bed-actions run (`charly check run`'s
// live stage on a disposable bed) the bed's OWN run: steps -- the Deploy section -- execute
// between its checks; the install timeline's run: steps (Candy, Box) stay skipped, and with
// the flag off every mutating step stays skipped (plain `check live`, verify-only).
func TestRunPlan_BedActionsExecuteOnlyTheBedsOwnRunSteps(t *testing.T) {
	set := func() *spec.LabelDescriptionSet {
		return &spec.LabelDescriptionSet{
			Candy: []spec.LabeledDescription{{Origin: "candy:x", Step: []spec.Step{
				{Run: "install it", Command: "true"},
			}}},
			Box: []spec.LabeledDescription{{Origin: "box:y", Step: []spec.Step{
				{Run: "configure it", Command: "true"},
			}}},
			Deploy: []spec.LabeledDescription{{Origin: "pod:bed", Step: []spec.Step{
				{Run: "resize the stream", Command: "true"},
				{Check: "the stream followed", Verb: "http", Input: map[string]any{"http": "x"}},
			}}},
		}
	}
	for _, tc := range []struct {
		name       string
		bedActions bool
		want       []spec.Status
	}{
		{"bed actions", true, []spec.Status{spec.StatusSkip, spec.StatusSkip, spec.StatusPass, spec.StatusPass}},
		{"plain check live", false, []spec.Status{spec.StatusSkip, spec.StatusSkip, spec.StatusSkip, spec.StatusPass}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vr := &fakeVerbResolver{known: true, result: spec.CheckOutput{}}
			pc := &fakePlanContext{env: map[string]string{}, verifyOnly: true, bedActions: tc.bedActions, verbs: vr}
			out := RunPlan(context.Background(), pc, set(), false)
			if len(out) != len(tc.want) {
				t.Fatalf("RunPlan -> %d results, want %d", len(out), len(tc.want))
			}
			for i, w := range tc.want {
				if out[i].Result.Status != w {
					t.Errorf("step %d -> %v %q, want %v", i, out[i].Result.Status, out[i].Result.Message, w)
				}
			}
		})
	}
}

func TestRunPlan_HarnessStepGraded(t *testing.T) {
	g := &stubGrader{}
	pc := &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{}, grader: g}
	set := &spec.LabelDescriptionSet{Candy: []spec.LabeledDescription{{
		Origin:      "candy:x",
		Description: "the goal",
		Step:        []spec.Step{{HarnessCheck: "assess it"}},
	}}}
	out := RunPlan(context.Background(), pc, set, false)
	if len(out) != 1 || out[0].Result.Status != spec.StatusPass || out[0].Result.Message != "graded" {
		t.Fatalf("harness step → %+v, want graded pass", out)
	}
	if g.got.Description != "the goal" || !g.got.ReadOnly {
		t.Errorf("grader request = %+v, want desc 'the goal' + ReadOnly (harness_check)", g.got)
	}
}

func TestRunPlan_HarnessStepNoGrader_StrictFails(t *testing.T) {
	pc := &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{}}
	set := &spec.LabelDescriptionSet{Candy: []spec.LabeledDescription{{
		Origin: "candy:x",
		Step:   []spec.Step{{HarnessCheck: "assess it"}},
	}}}
	strict := RunPlan(context.Background(), pc, set, true)
	if strict[0].Result.Status != spec.StatusFail {
		t.Errorf("strict + no grader → %v, want spec.StatusFail", strict[0].Result.Status)
	}
	lax := RunPlan(context.Background(), pc, set, false)
	if lax[0].Result.Status != spec.StatusSkip {
		t.Errorf("lax + no grader → %v, want spec.StatusSkip", lax[0].Result.Status)
	}
}
