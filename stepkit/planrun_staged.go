package stepkit

import (
	"context"
	"sync"

	"github.com/opencharly/spec/spec"
)

// planrun_staged.go — the walk over a bed's members. A bed's plan is the union of its
// members' steps, and the walk lives here so any plugin candy that runs a bed plan drives
// the semantics the check engine uses.
//
// Members run one after another, or concurrently when `parallel` is set, each on its own
// Runner (never a shared one); a member's steps keep their authored order. Results are
// ordered by member, then by step, never by completion time. A failing step cancels no
// sibling member: tear-down is the caller's.

// MemberRun is ONE member's contribution to a bed walk: its already-collected
// plan set plus an INDEPENDENT Runner (PlanContext) for that member. A4 — the
// walk NEVER shares one Runner across members; every concurrently-executing
// step of a different member runs on that member's own Runner.
type MemberRun struct {
	// Origin is the member's origin key ("deploy:<name>" / "vm:<name>"/…),
	// used for deterministic result ordering (venue-keyed).
	Origin string
	// Set is the member's collected plan (include-expanded, overlay-merged).
	Set *spec.LabelDescriptionSet
	// Runner is the member's OWN independent PlanContext. Never nil for a
	// member with steps; the walk calls Scenario/SetScenario on it (one
	// scenario per member for the whole walk).
	Runner PlanContext
}

// memberFlat is one member's flattened plan steps (authored order).
type memberFlat struct {
	flat []flatStep
}

// RunPlanStaged executes a bed's member plans per the model above. members are in authored order; strict
// selects the agent-grader no-grader disposition (see RunPlan).
func RunPlanStaged(ctx context.Context, members []MemberRun, parallel bool, strict bool) []spec.StepResult {
	flats := make([]memberFlat, 0, len(members))
	for mi := range members {
		set := members[mi].Set
		if set == nil {
			continue
		}
		// The section ORDER is the walk order (candy, box, deploy); the `bed` flag marks the
		// deployment's own steps, the only ones a bed-actions run may execute while mutating.
		sections := []struct {
			steps []spec.LabeledDescription
			bed   bool
		}{
			{steps: set.Candy},
			{steps: set.Box},
			{steps: set.Deploy, bed: true},
		}
		var flat []flatStep
		for _, sec := range sections {
			for _, ld := range sec.steps {
				for i, s := range ld.Step {
					flat = append(flat, flatStep{origin: ld.Origin, desc: ld.Description, idx: i, step: s, bed: sec.bed, vars: ld.Vars})
				}
			}
		}
		flats = append(flats, memberFlat{flat: flat})
	}
	if parallel {
		return runParallelMembers(ctx, members, flats, strict)
	}
	return runSequentialMembers(ctx, members, flats, strict)
}

// runSequentialMembers executes each member's plan in authored order — today's
// walk (one scenario per member, restored after). No concurrency: same order,
// same semantics as calling RunPlan per member.
func runSequentialMembers(ctx context.Context, members []MemberRun, flats []memberFlat, strict bool) []spec.StepResult {
	out := make([]spec.StepResult, 0, totalFlatSteps(flats))
	for mi := range flats {
		out = append(out, runOneMemberSteps(ctx, members[mi].Runner, flats[mi].flat, strict)...)
	}
	return out
}

// totalFlatSteps sums the flat step counts across members for result-slice
// preallocation.
func totalFlatSteps(flats []memberFlat) int {
	n := 0
	for _, mf := range flats {
		n += len(mf.flat)
	}
	return n
}

// runParallelMembers executes each member's WHOLE plan concurrently on that
// member's own Runner (whole-member-plan concurrency, `parallel: true`). Per
// member: one scenario for the whole plan (like RunPlan). Results land in
// per-member slices whose shared summary append serializes under one mutex;
// the final order is member-authored (venue-keyed deterministic).
func runParallelMembers(ctx context.Context, members []MemberRun, flats []memberFlat, strict bool) []spec.StepResult {
	col := newResultCollector(len(members))
	var wg sync.WaitGroup
	for mi := range flats {
		if members[mi].Runner == nil {
			continue
		}
		wg.Add(1)
		go func(mi int) {
			defer wg.Done()
			res := runOneMemberSteps(ctx, members[mi].Runner, flats[mi].flat, strict)
			col.set(mi, res)
		}(mi)
	}
	wg.Wait() // drain — every member finishes; failures never cancel siblings
	return col.ordered()
}

// runOneMemberSteps executes one member's flat steps in authored order against
// the member's own Runner, with ONE scenario for the whole run (mirrors
// RunPlan's scenario lifecycle: fresh context, restored after) and the
// background reaping RunPlan performs at the end of a plan walk.
func runOneMemberSteps(ctx context.Context, pc PlanContext, flat []flatStep, strict bool) []spec.StepResult {
	if pc == nil || len(flat) == 0 {
		return nil
	}
	planCtx := NewScenarioContext()
	orig := pc.Scenario()
	pc.SetScenario(planCtx)
	defer pc.SetScenario(orig)

	out := make([]spec.StepResult, 0, len(flat))
	for _, fs := range flat {
		if !observes(pc.Mode(), &fs.step) {
			continue // another command's check: not part of this one (§16.5)
		}
		stepID := EffectiveStepID(&fs.step, fs.origin, fs.idx)
		out = append(out, runUnit(ctx, pc, fs, planCtx, stepID, strict))
	}
	for _, pid := range planCtx.SnapshotBackgrounds() {
		_ = sendSIGTERM(pid)
	}
	return out
}

// resultCollector is the concurrency-safe result assembly (task 6): one mutex
// serializes every append into the shared per-member summaries; the final
// []spec.StepResult is assembled in venue-keyed deterministic order (member order,
// authored step order within a member).
type resultCollector struct {
	mu      sync.Mutex
	members [][]spec.StepResult
}

func newResultCollector(n int) *resultCollector {
	return &resultCollector{members: make([][]spec.StepResult, n)}
}

// set stores a member's results: one member, one call.
func (c *resultCollector) set(mi int, res []spec.StepResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if mi < len(c.members) {
		c.members[mi] = res
	}
}

// ordered assembles the venue-keyed deterministic summary: members in authored
// order; within a member, steps in authored order.
func (c *resultCollector) ordered() []spec.StepResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []spec.StepResult
	for _, memberRes := range c.members {
		out = append(out, memberRes...)
	}
	return out
}

// observes reports whether a walk in mode runs step: a box check observes the built artifact,
// a live walk a realized deployment (D-VERB-7). A step that is not a check belongs to both.
func observes(mode spec.CheckRunMode, step *spec.Step) bool {
	phase := step.CheckPhase()
	return phase == "" || (phase == "artifact") == (mode == spec.CheckModeBox)
}
