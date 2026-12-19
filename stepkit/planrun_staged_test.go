package stepkit

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/opencharly/spec/spec"
)

// --- the bed-member walk ---
//
// TDD coverage for stepkit.RunPlanStaged: authored member order, each member on
// its OWN Runner (A4), `parallel:` whole-member concurrency, same-member
// authored order, deterministic venue-keyed result order, mutex-serialized
// collection (race-safe), and the drain semantics (a member failure never
// stops other members).

// recordingResolver records every dispatched verb's keyword with a barrier that
// lets a test prove concurrency: when barrier != nil, the resolver signals
// entry and blocks until the barrier is closed.
type recordingResolver struct {
	mu      sync.Mutex
	started []string
	ended   []string
	barrier chan struct{}
	fail    map[string]bool // verb keyword -> fail
	delay   time.Duration
}

func (f *recordingResolver) RunVerb(_ context.Context, op *spec.Step) (spec.CheckOutput, bool, error) {
	kind := VerbOf(op)
	f.mu.Lock()
	f.started = append(f.started, kind)
	f.mu.Unlock()
	if f.barrier != nil {
		f.barrier <- struct{}{}
		<-f.barrier
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	f.ended = append(f.ended, kind)
	f.mu.Unlock()
	if f.fail[kind] {
		return spec.CheckOutput{ExitStatus: 1, Stderr: "forced fail " + kind}, true, nil
	}
	return spec.CheckOutput{Stdout: "ok " + kind}, true, nil
}

// newRecordingPC builds an independent fake PlanContext with its own resolver.
func newRecordingPC(r *recordingResolver) *fakePlanContext {
	return &fakePlanContext{env: map[string]string{}, verbs: r}
}

// memberStep builds a member's check step.
func memberStep(text string) spec.Step {
	return spec.Step{Check: text, Phase: "deployment", Verb: "p"}
}

// TestRunPlanStaged_MemberStepsConcurrentIndependentRunners — within one walk,
// steps of DIFFERENT members run CONCURRENTLY on their own independent Runners.
// The barrier proves both members entered before either finished (concurrency),
// and separate fakePlanContext instances prove independent Runners (A4).
func TestRunPlanStaged_MemberStepsConcurrentIndependentRunners(t *testing.T) {
	ra := &recordingResolver{barrier: make(chan struct{})}
	rb := &recordingResolver{barrier: make(chan struct{})}
	pcA := newRecordingPC(ra)
	pcB := newRecordingPC(rb)
	if pcA == pcB {
		t.Fatal("independent runners must be distinct instances (A4)")
	}
	// Signal both started, then release both once both are in.
	go func() {
		<-ra.barrier // a entered
		<-rb.barrier // b entered
		ra.barrier <- struct{}{}
		rb.barrier <- struct{}{}
	}()

	members := []MemberRun{
		{Origin: "deploy:a", Runner: pcA, Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
			Origin: "deploy:a",
			Step:   []spec.Step{memberStep("a-step")},
		}}}},
		{Origin: "deploy:b", Runner: pcB, Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
			Origin: "deploy:b",
			Step:   []spec.Step{memberStep("b-step")},
		}}}},
	}
	done := make(chan []spec.StepResult, 1)
	go func() { done <- RunPlanStaged(context.Background(), members, true, false) }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: members did not run concurrently; one blocked forever waiting for the other")
	}
}

// TestRunPlanStaged_MemberFailureDrains — a member's failing step does not stop the other
// members: every step of every member is reported.
func TestRunPlanStaged_MemberFailureDrains(t *testing.T) {
	ra := &recordingResolver{fail: map[string]bool{"p": true}}
	rb := &recordingResolver{}
	members := []MemberRun{
		{Origin: "deploy:a", Runner: newRecordingPC(ra), Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
			Origin: "deploy:a",
			Step:   []spec.Step{memberStep("a-s1")},
		}}}},
		{Origin: "deploy:b", Runner: newRecordingPC(rb), Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
			Origin: "deploy:b",
			Step:   []spec.Step{memberStep("b-s1"), memberStep("b-s2")},
		}}}},
	}
	out := RunPlanStaged(context.Background(), members, false, false)
	if len(out) != 3 {
		t.Fatalf("got %d results, want 3 (drain: every step reported)", len(out))
	}
	if out[0].Result.Status != spec.StatusFail {
		t.Errorf("member a s1 -> %v, want spec.StatusFail", out[0].Result.Status)
	}
	if out[1].Result.Status != spec.StatusPass {
		t.Errorf("member b s1 -> %v, want spec.StatusPass (failure of a must not stop b)", out[1].Result.Status)
	}
	if out[2].Result.Status != spec.StatusPass {
		t.Errorf("member b s2 -> %v, want spec.StatusPass", out[2].Result.Status)
	}
}

// TestRunPlanStaged_ParallelWholeMemberPlans — `parallel:true` runs whole-member
// plans concurrently (barrier proves both members entered before either finished).
func TestRunPlanStaged_ParallelWholeMemberPlans(t *testing.T) {
	ra := &recordingResolver{barrier: make(chan struct{})}
	rb := &recordingResolver{barrier: make(chan struct{})}
	pcA := newRecordingPC(ra)
	pcB := newRecordingPC(rb)
	go func() {
		<-ra.barrier
		<-rb.barrier
		ra.barrier <- struct{}{}
		rb.barrier <- struct{}{}
	}()
	members := []MemberRun{
		{Origin: "deploy:a", Runner: pcA, Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
			Origin: "deploy:a",
			Step:   []spec.Step{memberStep("a-step")},
		}}}},
		{Origin: "deploy:b", Runner: pcB, Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
			Origin: "deploy:b",
			Step:   []spec.Step{memberStep("b-step")},
		}}}},
	}
	done := make(chan []spec.StepResult, 1)
	go func() { done <- RunPlanStaged(context.Background(), members, true, false) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: parallel whole-member plans did not run concurrently")
	}
}

// TestRunPlanStaged_SequentialWithoutParallel — without `parallel` and without
// parallel, today's sequential per-member walk: member order preserved, no
// concurrency (barrier would deadlock => use ordered completion instead).
func TestRunPlanStaged_SequentialWithoutParallel(t *testing.T) {
	ra := &recordingResolver{}
	rb := &recordingResolver{}
	members := []MemberRun{
		{Origin: "deploy:a", Runner: newRecordingPC(ra), Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
			Origin: "deploy:a",
			Step:   []spec.Step{memberStep("a1")},
		}}}},
		{Origin: "deploy:b", Runner: newRecordingPC(rb), Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
			Origin: "deploy:b",
			Step:   []spec.Step{memberStep("b1")},
		}}}},
	}
	out := RunPlanStaged(context.Background(), members, false, false)
	if len(out) != 2 {
		t.Fatalf("got %d results, want 2", len(out))
	}
	if out[0].Text != "a1" || out[1].Text != "b1" {
		t.Errorf("sequential order = [%q %q], want [a1 b1]", out[0].Text, out[1].Text)
	}
}

// TestRunPlanStaged_DeterministicVenueKeyedOrder — two runs produce the same
// result sequence (venue-keyed: members in authored order, steps in authored
// order within a member), regardless of completion timing.
func TestRunPlanStaged_DeterministicVenueKeyedOrder(t *testing.T) {
	build := func() []MemberRun {
		ra := &recordingResolver{delay: 5 * time.Millisecond}
		rb := &recordingResolver{delay: 50 * time.Millisecond}
		return []MemberRun{
			{Origin: "deploy:a", Runner: newRecordingPC(ra), Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
				Origin: "deploy:a",
				Step:   []spec.Step{memberStep("a1"), memberStep("a2")},
			}}}},
			{Origin: "deploy:b", Runner: newRecordingPC(rb), Set: &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
				Origin: "deploy:b",
				Step:   []spec.Step{memberStep("b1"), memberStep("b2")},
			}}}},
		}
	}
	first := RunPlanStaged(context.Background(), build(), true, false)
	second := RunPlanStaged(context.Background(), build(), true, false)
	texts := func(out []spec.StepResult) []string {
		s := make([]string, 0, len(out))
		for _, r := range out {
			s = append(s, r.Text)
		}
		return s
	}
	t1, t2 := texts(first), texts(second)
	if len(t1) != 4 {
		t.Fatalf("run 1: %d results, want 4", len(t1))
	}
	for i := range t1 {
		if t1[i] != t2[i] {
			t.Errorf("order differs at %d: %q vs %q — result order must be deterministic", i, t1[i], t2[i])
		}
	}
	// venue-keyed: every member's steps appear consecutively, in authored order.
	want := []string{"a1", "a2", "b1", "b2"}
	for i, w := range want {
		if t1[i] != w {
			t.Errorf("result %d = %q, want %q (venue-keyed: a then b, authored order)", i, t1[i], w)
		}
	}
}

// TestRunPlanStaged_EveryStepRuns — every step a member's set carries
// executes in authored position, never dropped.
func TestRunPlanStaged_EveryStepRuns(t *testing.T) {
	r := &recordingResolver{}
	pc := newRecordingPC(r)
	set := &spec.LabelDescriptionSet{Deploy: []spec.LabeledDescription{{
		Origin: "deploy:a",
		Step: []spec.Step{
			memberStep("first"),
			memberStep("second"),
		},
	}}}
	out := RunPlanStaged(context.Background(), []MemberRun{{Origin: "deploy:a", Runner: pc, Set: set}}, false, false)
	if len(out) != 2 {
		t.Fatalf("got %d results, want 2 (every step must run)", len(out))
	}
	if out[0].Text != "first" || out[1].Text != "second" {
		t.Errorf("order = [%q %q], want [first second]", out[0].Text, out[1].Text)
	}
}
