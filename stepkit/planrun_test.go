package stepkit

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// fakeVerbResolver returns a canned result for every verb, recording the last op it saw
// (both the resolved verb word and the full *spec.Step, e.g. for asserting Origin-stamping or
// post-expansion Input values).
//
// delay makes the verb take that long BEFORE it returns its canned result. It models the
// in-process verb that runs PAST its step's timeout: the context is cancelled while the
// verb keeps working, and the verb returns whatever it computed.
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
	// classify is the host's answer to ClassifyUnresolved; nil ⇒ UnresolvedConditional.
	classify func(op *spec.Step, name string) UnresolvedClass
}

func (c *fakePlanContext) ClassifyUnresolved(op *spec.Step, name string) UnresolvedClass {
	if c.classify == nil {
		return UnresolvedConditional
	}
	return c.classify(op, name)
}

func (c *fakePlanContext) Mode() spec.CheckRunMode               { return c.mode }
func (c *fakePlanContext) VerifyOnly() bool                      { return c.verifyOnly }
func (c *fakePlanContext) BedActions() bool                      { return c.bedActions }
func (c *fakePlanContext) SkipDeterministicRun() bool            { return c.skipRun }
func (c *fakePlanContext) EffectiveEnv() map[string]string       { return c.env }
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

// TestRunOne_DeadAssertionFailsNotSkips pins that a dead assertion fails: an
// unresolved name the HOST says no mode or scope can supply, on an ASSERT-ONLY step, is an
// authoring error and must FAIL. Delivering it as a skip would report a plan whose assertions
// cannot run as passing. `CANDY_DIR` is such a name: a candy var that a `check:`'s env
// can never carry by construction.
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

// TestRunOne_NoClassifierIsBehaviourPreserving pins that without a classifier every
// unresolved name is UnresolvedConditional (a skip).
func TestRunOne_NoClassifierIsBehaviourPreserving(t *testing.T) {
	pc := &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{}} // no classifier
	r := RunOne(context.Background(), pc, deadVarOp("CANDY_DIR", spec.DoAssert))
	if r.Status != spec.StatusSkip {
		t.Fatalf("with no classifier installed the verdict must be unchanged → %v %q, want spec.StatusSkip", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "CANDY_DIR") {
		t.Errorf("the skip must still name the unresolved variable; got %q", r.Message)
	}
	// The same op WITH a classifier that says the name can never resolve fails.
	pc.classify = func(*spec.Step, string) UnresolvedClass { return UnresolvedUnknown }
	if r2 := RunOne(context.Background(), pc, deadVarOp("CANDY_DIR", spec.DoAssert)); r2.Status != spec.StatusFail {
		t.Fatalf("opt-in must change the verdict → %v %q, want spec.StatusFail", r2.Status, r2.Message)
	}
}

// TestRunOne_ConditionalUnresolvedStillSkips is the other half of the contract: a name the host
// CAN supply in another mode or scope (a deploy-only var under build scope, an unmounted volume)
// skips: failing every unresolvable var would turn inapplicable steps red.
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

// TestRunOne_UnknownUnresolvedOnMutatingStepStillSkips: even a name nothing declares skips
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
// decided FIRST and fails, independent of the classifier.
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

// TestAStepPastItsTimeoutFails: the timeout decides the verdict (D-PROTO-8). An in-process verb whose context is cancelled
// returns whatever it computed, which is no evidence, so a step past its timeout fails whatever its verb answered.
func TestAStepPastItsTimeoutFails(t *testing.T) {
	for _, c := range []struct {
		name    string
		timeout string
		delay   time.Duration
		pass    bool
	}{
		{"past its timeout", "30ms", 300 * time.Millisecond, false},
		{"inside its timeout", "5s", 5 * time.Millisecond, true},
		{"with no timeout written", "", 5 * time.Millisecond, true},
	} {
		for keyword, step := range map[string]*spec.Step{"check": pluginOp(), "run": runOp()} {
			step.Timeout = c.timeout
			pc := &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{known: true, result: spec.CheckOutput{Stdout: "ok"}, delay: c.delay}}
			r := RunOne(context.Background(), pc, step)
			if (r.Status == spec.StatusPass) != c.pass || r.DeadlineExceeded == c.pass {
				t.Errorf("a %s step %s: %v, deadline exceeded %v: %q", keyword, c.name, r.Status, r.DeadlineExceeded, r.Message)
			}
			if !c.pass && !strings.Contains(r.Message, "its timeout of 30ms") {
				t.Errorf("a %s step %s says %q, and not which timeout ended it", keyword, c.name, r.Message)
			}
		}
	}
}

// TestAWrittenTimeoutIsTheOneInForce: a timeout is neither raised nor lowered, and one that is none runs nothing.
func TestAWrittenTimeoutIsTheOneInForce(t *testing.T) {
	for written, want := range map[string]time.Duration{"": 60 * time.Second, "2s": 2 * time.Second, "10m": 10 * time.Minute, "soon": 0, "0s": 0, "-1s": 0} {
		step := &spec.Step{Run: "act", Command: "true", Timeout: written}
		got, err := Timeout(step.Timeout)
		if got != want || (err == nil) != (want > 0) {
			t.Errorf("the timeout %q is %s, error %v, want %s", written, got, err, want)
		}
		if written == "soon" && !strings.Contains(err.Error(), "invalid duration") {
			t.Errorf("the timeout %q: %v, which does not say that it is no duration", written, err)
		}
		if want == 0 {
			if r := RunOne(context.Background(), &fakePlanContext{env: map[string]string{}}, step); r.Status != spec.StatusFail || !strings.Contains(r.Message, "invalid timeout") {
				t.Errorf("a step with the timeout %q: %v %q", written, r.Status, r.Message)
			}
		}
	}
}

// asVenue records the scripts it is asked to run.
type asVenue struct{ scripts []string }

func (v *asVenue) RunCapture(_ context.Context, script string) (string, string, int, error) {
	v.scripts = append(v.scripts, script)
	return "", "", 0, nil
}
func (*asVenue) Kind() string { return "host" }

// TestARunStepActsAsItsUserLikeACheck: a run step changes to its run_as user the way a check does, by RunCaptureAs of
// the contract, which ends that user's processes with the step and hands the venue's variables along.
func TestARunStepActsAsItsUserLikeACheck(t *testing.T) {
	for _, step := range []*spec.Step{
		{Run: "act", Command: "id -un", RunAs: "postgres"},
		{Run: "act", Command: "id -un", RunAs: "postgres", Background: true},
		{Run: "act", Command: "id -un", Scope: "system"},
		{Run: "act", Command: "id -un", Scope: "user"},
	} {
		script := RenderRunCommand(step, "", nil)
		if step.Background {
			script = "( " + script + " ) </dev/null >/dev/null 2>&1 &"
		}
		want, got := &asVenue{}, &asVenue{}
		if _, _, _, err := specexec.RunCaptureAs(t.Context(), want, script, accountOf(step)); err != nil {
			t.Fatal(err)
		}
		r := RunOne(t.Context(), NewRunner(RunnerConfig{Exec: got}), step)
		if r.Status != spec.StatusPass || !reflect.DeepEqual(got.scripts, want.scripts) {
			t.Errorf("%+v: %v %q ran %q, want %q", step, r.Status, r.Message, got.scripts, want.scripts)
		}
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

// D-PROTO-8: a try whose caller ended first did not run into its own timeout, and passes nothing either.
func TestAStepThatItsCallerEndsFailsAndSaysSo(t *testing.T) {
	deadline, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	cancelled, stop := context.WithCancelCause(t.Context())
	stop(errors.New("a sibling failed"))
	for want, ctx := range map[string]context.Context{"cancelled before it ended: context deadline exceeded": deadline, "cancelled before it ended: a sibling failed": cancelled} {
		for _, step := range []*spec.Step{pluginOp(), runOp()} {
			step.Timeout = "30s"
			pc := &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{known: true, result: spec.CheckOutput{Stdout: "ok"}, delay: 60 * time.Millisecond}}
			if r := RunOne(ctx, pc, step); r.Status != spec.StatusFail || r.DeadlineExceeded || !strings.Contains(r.Message, want) || strings.Contains(r.Message, "its timeout") {
				t.Errorf("%v, deadline exceeded %v: %q, want %q", r.Status, r.DeadlineExceeded, r.Message, want)
			}
		}
	}
}

// nestedVerb runs a step of its own, as long as the context of the outer one lets it.
type nestedVerb struct{ inner *CheckResult }

func (v nestedVerb) RunVerb(ctx context.Context, _ *spec.Step) (spec.CheckOutput, bool, error) {
	step := pluginOp()
	step.Timeout = "30s"
	*v.inner = RunOne(ctx, &fakePlanContext{env: map[string]string{}, verbs: &fakeVerbResolver{known: true, delay: 60 * time.Millisecond}}, step)
	return spec.CheckOutput{}, true, nil
}

// TestAStepInsideAStepNamesWhoEndedIt: the timeout of the outer step is not the one of the step it runs.
func TestAStepInsideAStepNamesWhoEndedIt(t *testing.T) {
	var inner CheckResult
	step := pluginOp()
	step.Timeout = "30ms"
	outer := RunOne(t.Context(), &fakePlanContext{env: map[string]string{}, verbs: nestedVerb{&inner}}, step)
	if !outer.DeadlineExceeded || !strings.Contains(outer.Message, "ran into its timeout of 30ms") {
		t.Errorf("the outer step: deadline exceeded %v: %q", outer.DeadlineExceeded, outer.Message)
	}
	if inner.Status != spec.StatusFail || inner.DeadlineExceeded || !strings.Contains(inner.Message, "cancelled before it ended: a step's timeout of 30ms") {
		t.Errorf("the inner step: %v, deadline exceeded %v: %q", inner.Status, inner.DeadlineExceeded, inner.Message)
	}
}

// TestAStepOfACandyActsAsRoot: a plan's walk knows whose a step is by its origin (D-IR-8).
func TestAStepOfACandyActsAsRoot(t *testing.T) {
	for origin, account := range map[string]spec.Account{"candy:db": "root", "pod:db": ""} {
		got, want := &asVenue{}, &asVenue{}
		step := spec.Step{Run: "act", Command: "id -un"}
		result := RunPlan(t.Context(), NewRunner(RunnerConfig{Exec: got}), &spec.LabelDescriptionSet{Candy: []spec.LabeledDescription{{Origin: origin, Step: []spec.Step{step}}}}, false)[0].Result
		if _, _, _, err := specexec.RunCaptureAs(t.Context(), want, RenderRunCommand(&step, "", nil), account); err != nil {
			t.Fatal(err)
		}
		if result.Status != spec.StatusPass || !reflect.DeepEqual(got.scripts, want.scripts) {
			t.Errorf("%s: %v %q ran %q, want %q", origin, result.Status, result.Message, got.scripts, want.scripts)
		}
	}
}

// slowGrader passes once its context has ended, or fails after ten seconds.
type slowGrader struct{}

func (slowGrader) Grade(ctx context.Context, _ GraderRequest) CheckResult {
	select {
	case <-ctx.Done():
		return CheckResult{CheckResult: spec.CheckResult{Status: spec.StatusPass, Message: "graded"}}
	case <-time.After(10 * time.Second):
		return CheckResult{CheckResult: spec.CheckResult{Status: spec.StatusFail, Message: "the grader has no deadline"}}
	}
}

// D-VERB-3: every step takes `timeout`, a harness step too.
func TestAHarnessStepHasItsTimeout(t *testing.T) {
	grade := func(step spec.Step, g StepGrader) spec.StepResult {
		pc := &fakePlanContext{env: map[string]string{}, grader: g}
		return RunPlan(t.Context(), pc, &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{Origin: "pod:x", Step: []spec.Step{step}}}}, false)[0]
	}
	for _, c := range []struct{ timeout, want string }{{"30ms", "ran into its timeout of 30ms"}, {"soon", `invalid timeout "soon"`}} {
		for _, step := range []spec.Step{{HarnessCheck: "it works", Timeout: c.timeout}, {HarnessRun: "make it work", Timeout: c.timeout}} {
			if r := grade(step, slowGrader{}).Result; r.Status != spec.StatusFail || !strings.Contains(r.Message, c.want) {
				t.Errorf("timeout %q: %v %q, want %q", c.timeout, r.Status, r.Message, c.want)
			}
		}
	}
	if r := grade(spec.Step{HarnessCheck: "it works"}, &stubGrader{}).Result; r.Status != spec.StatusPass || r.Message != "graded" {
		t.Errorf("a harness step that ends in time: %v %q", r.Status, r.Message)
	}
}

// D-IR-8: a run step acts as its run_as, else as root for the scope `system`, else as the venue's user.
func TestARunStepActsAsTheAccountItNames(t *testing.T) {
	for _, c := range []struct {
		step spec.Step
		want spec.Account
	}{
		{spec.Step{}, ""},
		{spec.Step{Scope: "user"}, ""},
		{spec.Step{Scope: "system"}, "root"},
		{spec.Step{RunAs: "postgres"}, "postgres"},
		{spec.Step{RunAs: "postgres", Scope: "system"}, "postgres"},
		{spec.Step{Origin: "candy:db"}, "root"},
		{spec.Step{Origin: "candy:db", Scope: "user"}, ""},
		{spec.Step{Origin: "candy:db", RunAs: "postgres"}, "postgres"},
		{spec.Step{Origin: "pod:db"}, ""},
	} {
		if got := accountOf(&c.step); got != c.want {
			t.Errorf("%q, run_as %q, scope %q: %q, want %q", c.step.Origin, c.step.RunAs, c.step.Scope, got, c.want)
		}
	}
}
