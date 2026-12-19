package stepkit

import (
	"context"
	"fmt"
	"maps"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/opencharly/spec/spec"
)

// planrun.go — the check-engine plan walk, dissolved out of charly core into sdk/kit so ANY
// plugin candy that runs a plan drives the SAME loop the check engine uses. The walk
// (RunOne / RunPlan / runUnit) reaches the host through three interfaces: PlanContext (the
// driver surface — mode, distros, env, venue swap, per-verb do-mode), VerbResolver (the
// verb-dispatch seam, satisfied by the core provider registry — the plan's ONE named
// blocker), and StepGrader (the agent-step grader). The host-serving atoms
// (endpoint/venue/container resolution, HTTP-do, the provider registry, the CUE loader) STAY
// in core behind those seams; only the vocabulary-independent walk lives here.

// GraderRequest is the harness grader's input for one harness_check: or harness_run: step.
type GraderRequest struct {
	Description string
	Keyword     string
	Text        string
	// ReadOnly is true for harness_check: (assessment only), false for harness_run:.
	ReadOnly bool
}

// StepGrader judges a harness step. The host impl runs the harness the step names against
// the live target; nil when none is bound (the step is then skipped, or fails under strict).
type StepGrader interface {
	Grade(ctx context.Context, req GraderRequest) CheckResult
}

// VerbResolver is the verb-dispatch seam — the ONE thing the walk needs from the core
// provider registry. The core impl resolves the op's verb word and runs it (in-proc
// CheckVerbProvider fast path or out-of-process Invoke envelope), threading the live host
// CheckContext it owns; the walk never sees a provider type or the registry.
// VerbResolver's methods return spec.CheckResult (not the richer stepkit.CheckResult) — FLOOR-SLIM
// Unit 4: the host-side implementer (charly's hostVerbResolver) dispatches through the
// core-only provider registry down to package-main's own CheckVerbProvider family, which never
// sets DeadlineExceeded (an engine-internal retry signal kit's OWN dispatch loop, below, stamps
// AFTER the verb call returns) — so the interface boundary needs only the wire-portable base.
type VerbResolver interface {
	// RunVerb resolves the step's verb word and runs it once, returning what it observed; the
	// walk judges it. (_, false, nil) means no such verb is registered, and an error that the
	// verb could not be called.
	RunVerb(ctx context.Context, step *spec.Step) (spec.CheckOutput, bool, error)
}

// PlanContext is the host-driver surface the plan walk consumes. The core *Runner implements
// it; a plugin running a plan in-proc supplies its own impl. Every method is kind-blind — no
// concrete kind, no provider word crosses this interface (spec.ExecContext is a plain
// vocabulary type; the grammar that consults it stays core behind ContextSkipReason /
// EffectiveDo).
type PlanContext interface {
	// Mode selects RunModeLive vs RunModeBox routing.
	Mode() spec.CheckRunMode
	// VerifyOnly restricts a plan walk to check: and harness_check: steps, skipping the
	// steps that change state — the check live / check box mode.
	VerifyOnly() bool
	// BedActions lets a verify-only walk EXECUTE the deployment's own run: steps — a bed's
	// actions, the plan's Deploy section — in authored order between its checks. Only
	// `charly check run`'s live stage on a disposable bed sets it (#CheckRunRequest
	// bed_actions, D-DEP-3); the Candy/Box install timeline stays skipped either way.
	BedActions() bool
	// SkipDeterministicRun skips run: install-timeline steps while still running check:
	// and the harness steps — the feature-run mode.
	SkipDeterministicRun() bool
	// EffectiveEnv builds the variable-expansion env for the current step (the resolver base
	// overlaid with cross-deployment ${HOST:…} addresses + the scenario captures).
	EffectiveEnv() map[string]string
	// ClassifyUnresolved reports whether `name` could be supplied to op in some OTHER mode or
	// scope (UnresolvedConditional), or could never resolve for a step of this kind
	// (UnresolvedUnknown). Only the host knows its own variable vocabulary, so only the host can
	// answer this; the walk uses the answer to tell a legitimate skip from a dead assertion
	// (opencharly/charly#865).
	ClassifyUnresolved(op *spec.Step, name string) UnresolvedClass
	// ProbeNeverHang is the per-probe-attempt never-hang ceiling for op.
	ProbeNeverHang(op *spec.Step) time.Duration
	// SwapVenue retargets the host executor/resolver to op's per-step venue for the duration
	// of one dispatch, returning a restore func (nil when no swap) and a non-empty failReason
	// when the venue could not be resolved (the op is reported FAIL). The core impl mutates
	// the *Runner it wraps, so EffectiveEnv + the verb dispatch see the swapped venue.
	SwapVenue(op *spec.Step) (restore func(), failReason string)
	// Scenario is the per-run capture/var context; SetScenario installs a fresh one for a
	// RunPlan walk (restored by the caller).
	Scenario() *ScenarioContext
	SetScenario(sc *ScenarioContext)
	// Verbs is the verb-dispatch seam; Grader is the agent-step grader (nil when unbound).
	Verbs() VerbResolver
	// Exec is the venue a run step acts on.
	Exec() spec.CheckExecutor
	Grader() StepGrader
}

// LabeledDescription + LabelDescriptionSet are CUE-sourced in spec (boxmetadata.cue, P2B, #60)
// and ALIASED here — spec.BoxMetadata.Description contains a *LabelDescriptionSet and spec sits
// below kit, so containment forces them down to spec (like VolumeMount → spec). Consumers keep
// using stepkit.LabelDescriptionSet / stepkit.LabeledDescription; the IsEmpty method lives in
// spec/labelset_methods.go beside the type.
type LabeledDescription = spec.LabeledDescription

type LabelDescriptionSet = spec.LabelDescriptionSet

// flatStep carries a plan step with its collection-time origin + the owning entity's
// description (for the agent grader).
type flatStep struct {
	origin string
	desc   string
	idx    int
	step   spec.Step
	// bed marks a step of the plan's Deploy section: the deployment's own steps, which a
	// bed-actions run executes even when they mutate (see PlanContext.BedActions).
	bed bool
	// vars is the declaring candy's `var:` map, carried on the step's description
	// (LabeledDescription.Vars). The walk supplies it to this step only, so a step sees its
	// OWN candy's values even when two candies declare the same name.
	vars map[string]string
}

// unresolvedOnAssertOnlyStep returns the unresolved names on an ASSERT-ONLY step that the host
// says no mode or scope can supply. Those assertions can never run, and they must not be
// delivered as a skip: a check that cannot run is not a check that passed (opencharly/charly#865).
// A mutating step is exempt — its scope may legitimately supply the name elsewhere, which is the
// skip the walk has always taken.
func unresolvedOnAssertOnlyStep(pc PlanContext, op *spec.Step, missing []string) []string {
	if op.Check == "" {
		return nil
	}
	var out []string
	for _, key := range missing {
		if pc.ClassifyUnresolved(op, unresolvedName(key)) == UnresolvedUnknown {
			out = append(out, key)
		}
	}
	return out
}

// RunOne handles all the per-check housekeeping (verb resolution, skip handling, variable
// expansion, venue swap, do-mode routing) and dispatches to a verb handler through the
// VerbResolver seam. The `eventually:` retry wraps the verb dispatch when requested.
//
// RunOne supplies no candy variables; the plan walk runs each step through runOne with the
// `var:` map of the description the step came from.
func RunOne(ctx context.Context, pc PlanContext, c *spec.Step) CheckResult {
	return runOne(ctx, pc, c, nil)
}

// VerbOf names what a step dispatches to: a check's verb, or a run step's command or render.
func VerbOf(s *spec.Step) string {
	switch {
	case s.Verb != "":
		return s.Verb
	case s.Command != "":
		return "command"
	case s.Render != nil:
		return "render"
	}
	return ""
}

// runOne is RunOne with the declaring candy's `var:` map (candyVars): a step's ${NAME} is
// substituted from that map together with the runner's auto-exports, the runner's values
// winning a name both declare (DESIGN `var`).
//
//nolint:gocyclo // verb dispatch router with venue-swap and retry: wrapper; branching is essential to the execution model
func runOne(ctx context.Context, pc PlanContext, c *spec.Step, candyVars map[string]string) CheckResult {
	start := time.Now()
	kind := VerbOf(c)
	result := CheckResult{CheckResult: spec.CheckResult{Step: c, Verb: kind}}
	settle := func() CheckResult {
		result.Elapsed = time.Since(start)
		result.Attempts = 1
		result.TotalElapsed = result.Elapsed
		return result
	}
	if kind == "" {
		result.Status = spec.StatusFail
		result.Message = "step names no verb, command or render"
		return settle()
	}
	// Per-step VENUE dispatch — swap executor + resolver + image for this check only.
	if restore, failReason := pc.SwapVenue(c); failReason != "" {
		result.Status = spec.StatusFail
		result.Message = failReason
		return settle()
	} else if restore != nil {
		defer restore()
	}

	// Expand variables in-place on a copy so repeated runs over the same check list don't
	// accumulate substitutions. The env overlays the scenario captures + ${HOST:…} onto the
	// resolver base, over the step's candy `var:` map.
	expanded := *c
	env := withCandyVars(candyVars, pc.EffectiveEnv())
	missing := ExpandOpVars(&expanded, env)
	if len(missing) > 0 {
		// An unresolved cross-deployment var (${HOST:…}) means the peer this probe targets is
		// UNREACHABLE — the probe's premise failed, so it FAILS (a SKIP there would be a fake
		// pass). Other unresolved vars are a legitimate SKIP *when the host can supply them
		// somewhere else* (a deploy-only var under build scope, an unmounted volume — inputs that
		// genuinely don't apply to this run). But a name NO mode or scope can supply to an
		// ASSERT-ONLY step is not an input that doesn't apply: it is an authoring error whose
		// assertion can never run, and delivering it as a SKIP is how a plan that quietly stopped
		// asserting keeps reading green (opencharly/charly#865).
		if hostMissing := FilterHostVars(missing); len(hostMissing) > 0 {
			result.Status = spec.StatusFail
			result.Message = fmt.Sprintf("peer unreachable — unresolved cross-deployment variable(s): %s", strings.Join(hostMissing, ", "))
		} else if dead := unresolvedOnAssertOnlyStep(pc, c, missing); len(dead) > 0 {
			result.Status = spec.StatusFail
			result.Message = fmt.Sprintf("assertion is DEAD — an assert-only step resolves only the runner's auto-exported variables, so these names can never resolve here: %s", strings.Join(dead, ", "))
		} else {
			result.Status = spec.StatusSkip
			result.Message = fmt.Sprintf("unresolved variables: %s", strings.Join(missing, ", "))
		}
		return settle()
	}

	// Verb dispatch, wrapped in the `retry:` loop when requested.
	dispatch := func() CheckResult {
		// Per-probe never-hang: bound THIS attempt so a wedged probe is cancelled individually
		// and the pass continues. RunWithRetry calls dispatch once per attempt, so each
		// retry gets a FRESH bound; the author's timeout: and retry: operate inside it.
		neverHang := pc.ProbeNeverHang(&expanded)
		ctx, cancel := context.WithTimeout(ctx, neverHang)
		defer cancel()
		var dr CheckResult
		// A run step acts on its venue (D-VERB-5); a check's verb observes.
		if expanded.Run != "" {
			dr.CheckResult = runAct(ctx, pc, &expanded)
		} else {
			switch out, ok, err := pc.Verbs().RunVerb(ctx, &expanded); {
			case err != nil:
				dr.Status, dr.Message = spec.StatusFail, err.Error()
			case !ok:
				dr.Status, dr.Message = spec.StatusSkip, fmt.Sprintf("unknown verb %q", kind)
			default:
				dr.CheckResult = Judge(&expanded, out)
			}
		}
		// If THIS attempt's per-attempt deadline fired, the probe ran too long — an
		// AUTHORITATIVE "too slow" failure, flagged so the killed-probe retry does not futilely
		// re-run a probe that will only re-hang and re-hit the same deadline.
		if ctx.Err() == context.DeadlineExceeded {
			dr.DeadlineExceeded = true
			// ENFORCE, not merely annotate. The attempt did not finish, so its verdict is not
			// evidence — and a step that reports success it never produced is the one failure a
			// gate cannot see. A `command:` step is safe by accident: the exec layer turns a
			// killed process into an error, so the verb returns fail. An IN-PROCESS verb is
			// not: it returns whatever it computed when its context was cancelled, and the
			// `task:` hop is exactly that — the nested walk is cut short, produces no completed
			// step, and the hop's aggregate branch ("ran 1 task(s), 0 step(s) failed") reports
			// PASS over a nested run that never produced its evidence. The step read green, the
			// gate read green, and the missing evidence was invisible in a 30-step report
			// (opencharly/sdk#454). So the deadline decides the verdict: the attempt is over,
			// and an attempt that was killed has not passed.
			dr.Status = spec.StatusFail
			// NAME the deadline in the message. The exec layer reports only
			// "process terminated by signal (signal: killed)", which describes the
			// mechanism of death and not its cause — so a step killed by THIS bound
			// reads as a crash in whatever the step was running, and the reader goes
			// looking for a bug in their own command. The bound is known right here;
			// not saying so is what makes it a diagnostic dead end. A legitimately
			// slow step raises it with `timeout:` (ProbeNeverHang honours a longer
			// authored value), which is the mechanism's own parameter.
			dr.Message = AnnotateNeverHangKill(dr.Message, neverHang)
		}
		return dr
	}

	result = RunWithRetry(ctx, &expanded, dispatch)
	result.Step = c
	result.Verb = kind
	result.Elapsed = time.Since(start)
	// RunWithRetry sets TotalElapsed relative to its own start; prefer that for
	// multi-attempt cases. For single-attempt, Elapsed ≈ TotalElapsed.
	if result.TotalElapsed == 0 {
		result.TotalElapsed = result.Elapsed
	}
	return result
}

// RunPlan executes the flat plan in a LabelDescriptionSet (already collected +
// include-expanded + overlay-merged) against the plan context, returning per-step results.
//
// The context's mode selects which steps execute: VerifyOnly (check live / box) runs check:
// and harness_check: only; provision-and-verify (default) runs every step in order. Harness
// steps route to the grader; run and check dispatch through RunOne.
func RunPlan(ctx context.Context, pc PlanContext, set *LabelDescriptionSet, strict bool) []StepResult {
	if set == nil {
		return nil
	}
	// A single member: the one walk (planrun_staged.go).
	return RunPlanStaged(ctx, []MemberRun{{Runner: pc, Set: set}}, false, strict)
}

// runUnit executes one plan step and returns its result.
func runUnit(ctx context.Context, pc PlanContext, fs flatStep, stepCtx *ScenarioContext, stepID string, strict bool) StepResult {
	step := fs.step
	sr := StepResult{
		Keyword: string(KeywordOf(&step)),
		Text:    step.KeywordText(),
		Origin:  fs.origin,
		StepID:  stepID,
	}

	// VerifyOnly: skip mutating steps (run:/harness_run:) -- except a bed's own actions in a
	// bed-actions run, which execute in authored order (D-VERB-1: the one step that
	// changes state is a run: step; D-DEP-3: a disposable bed authorizes it).
	if pc.VerifyOnly() && step.Mutates() && (!pc.BedActions() || !fs.bed) {
		sr.Result = spec.CheckResult{Status: spec.StatusSkip, Message: "skipped — verify-only mode (mutating step)"}
		return sr
	}

	// feature-run (ADE acceptance "Run"): skip the DETERMINISTIC run: install-timeline steps
	// (mutating but not a harness step). The install ran at image-build; re-executing it against
	// a built/deployed target is redundant and fails for build-context steps.
	if pc.SkipDeterministicRun() && step.Mutates() && !step.IsHarness() {
		sr.Result = spec.CheckResult{Status: spec.StatusSkip, Message: "skipped — run: install-timeline step (feature-run verifies, does not re-install)"}
		return sr
	}

	// Harness steps route to the grader (read-only for harness_check:).
	if step.IsHarness() {
		if g := pc.Grader(); g != nil {
			// g.Grade returns the engine CheckResult (with the DeadlineExceeded flag the retry
			// loop reads); the StepResult wire field carries the embedded spec.CheckResult only.
			sr.Result = g.Grade(ctx, GraderRequest{
				Description: fs.desc,
				Keyword:     string(KeywordOf(&step)),
				Text:        step.KeywordText(),
				ReadOnly:    !step.Mutates(),
			}).CheckResult
			return sr
		}
		status := spec.StatusSkip
		msg := "harness step (no grader bound)"
		if strict {
			status = spec.StatusFail
			msg = "harness step (no grader bound) — strict mode"
		}
		sr.Result = spec.CheckResult{Status: status, Message: msg, Verb: "harness"}
		return sr
	}

	// The step's origin is not baked into the OCI label, so it is re-stamped here from the
	// flattened group's origin; RunOne consumers rely on it.
	op := step
	op.Origin = fs.origin
	stepCtx.CurrentStepID = stepID
	// RunOne returns the engine CheckResult (with DeadlineExceeded); the StepResult wire field
	// carries the embedded spec.CheckResult only (DeadlineExceeded is engine-internal, json:"-").
	sr.Result = runOne(ctx, pc, &op, fs.vars).CheckResult
	return sr
}

// KeywordOf returns the populated step keyword, or "" when none is set.
func KeywordOf(s *spec.Step) spec.StepKeyword {
	if k, err := s.StepKind(); err == nil {
		return k
	}
	return ""
}

// sendSIGTERM sends SIGTERM to a host-side PID. Best-effort.
func sendSIGTERM(pid int) error {
	if pid <= 0 {
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return nil
	}
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		if strings.Contains(err.Error(), "process already finished") ||
			strings.Contains(err.Error(), "no such process") {
			return nil
		}
		return err
	}
	return nil
}

// withCandyVars returns host overlaid on the declaring candy's `var:` map: the host's value
// wins a name both carry. With no candy variables the host's map is returned as-is, so a step
// whose candy declares none costs no copy. The result is a new map whenever both are
// non-empty; neither input is mutated.
func withCandyVars(candyVars, host map[string]string) map[string]string {
	if len(candyVars) == 0 {
		return host
	}
	merged := make(map[string]string, len(candyVars)+len(host))
	maps.Copy(merged, candyVars)
	maps.Copy(merged, host)
	return merged
}

// RenderSeam is the host's document renderer for a `render:` run step: the host resolves the step's `schema:` from the project's loaded CUE context (or
// fills its `skeleton:` from `${name}` placeholders with the step's `var:` and config) and
// returns the bytes the step writes to its `out:` path. The walk writes them; a plan context
// that does not implement the seam leaves the step unapplied, and the walk refuses it loudly.
type RenderSeam interface {
	RenderStep(ctx context.Context, step *spec.Step) ([]byte, error)
}

// runAct runs a run step's command on its venue, as its run_as user, under its guard. A
// `background: true` step starts its command detached and returns at once; a `render:` step
// writes the document the host's RenderSeam produced to its `out:` path.
func runAct(ctx context.Context, pc PlanContext, step *spec.Step) spec.CheckResult {
	exec := pc.Exec()
	if step.Render != nil {
		seam, ok := pc.(RenderSeam)
		if !ok {
			return spec.CheckResult{Status: spec.StatusFail, Message: "run step renders a document; this host supplies no renderer (opencharly/sdk#868)"}
		}
		body, err := seam.RenderStep(ctx, step)
		if err != nil {
			return spec.CheckResult{Status: spec.StatusFail, Message: "render: " + err.Error()}
		}
		_, stderr, exit, rerr := exec.RunCapture(ctx, RenderWriteScript(step.Render.Out, body))
		if rerr != nil {
			return spec.CheckResult{Status: spec.StatusFail, Message: "render: " + rerr.Error()}
		}
		if exit != 0 {
			return spec.CheckResult{Status: spec.StatusFail, Message: "render: writing " + string(step.Render.Out) + " failed: " + stderr}
		}
		return spec.CheckResult{Status: spec.StatusPass}
	}
	if step.Command == "" {
		return spec.CheckResult{Status: spec.StatusFail, Message: "run step carries neither a command nor a render block"}
	}
	script := RenderRunCommand(step, "", nil)
	if step.RunAs != "" {
		user, quoted := ShQuoteArg(step.RunAs), ShQuoteArg(script)
		script = fmt.Sprintf("[ \"$(id -un)\" = %s ] && exec sh -c %s; exec sudo -n -u %s sh -c %s", user, quoted, user, quoted)
	}
	if step.Background {
		script = "( " + script + " ) </dev/null >/dev/null 2>&1 &"
	}
	stdout, stderr, exit, err := exec.RunCapture(ctx, script)
	if err != nil {
		return spec.CheckResult{Status: spec.StatusFail, Message: "run: " + err.Error()}
	}
	return Judge(step, spec.CheckOutput{ExitStatus: exit, Stdout: stdout, Stderr: stderr})
}
