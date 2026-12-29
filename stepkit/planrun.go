package stepkit

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"syscall"
	"time"

	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// planrun.go — the check-engine plan walk, which lives in stepkit so ANY
// plugin candy that runs a plan drives the SAME loop the check engine uses. The walk
// (RunOne / RunPlan / runUnit) reaches the host through three interfaces: PlanContext (the
// driver surface — mode, verify-only, env, unresolved-classification, venue swap, scenario), VerbResolver (the
// verb-dispatch seam, satisfied by the core provider registry), and StepGrader (the agent-step grader). The host-serving atoms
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
	// Grade returns once ctx, which carries the step's timeout, has ended.
	Grade(ctx context.Context, req GraderRequest) CheckResult
}

// VerbResolver is the verb-dispatch seam — the ONE thing the walk needs from the core
// provider registry. The core impl resolves the op's verb word and runs it (in-proc
// CheckVerbProvider fast path or out-of-process Invoke envelope), threading the live host
// CheckContext it owns; the walk never sees a provider type or the registry.
// VerbResolver's RunVerb returns what the verb observed (spec.CheckOutput), never a verdict:
// the walk judges it (Judge) and stamps the engine-internal DeadlineExceeded itself, so the
// interface boundary needs only the wire-portable base. The host-side implementer dispatches
// through the core-only provider registry down to core's own check-verb providers.
type VerbResolver interface {
	// RunVerb resolves the step's verb word and runs it once, returning what it observed; the
	// walk judges it. (_, false, nil) means no such verb is registered, and an error that the
	// verb could not be called. It returns once ctx has ended: core bounds a call and its grace (D-PROTO-8).
	RunVerb(ctx context.Context, step *spec.Step) (spec.CheckOutput, bool, error)
}

// PlanContext is the host-driver surface the plan walk consumes. The stepkit Runner implements
// it (core wraps it); a plugin running a plan in-proc supplies its own impl. Every method is kind-blind — no
// concrete kind, no provider word crosses this interface.
type PlanContext interface {
	// Mode selects spec.CheckModeLive vs spec.CheckModeBox routing.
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
	// overlaid with cross-deployment ${HOST:…} addresses + the scenario's STEP_ID).
	EffectiveEnv() map[string]string
	// ClassifyUnresolved reports whether `name` could be supplied to op in some OTHER mode or
	// scope (UnresolvedConditional), or could never resolve for a step of this kind
	// (UnresolvedUnknown). Only the host knows its own variable vocabulary, so only the host can
	// answer this; the walk uses the answer to tell a legitimate skip from a dead assertion.
	ClassifyUnresolved(op *spec.Step, name string) UnresolvedClass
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
	// (spec.LabeledDescription.Vars). The walk supplies it to this step only, so a step sees its
	// OWN candy's values even when two candies declare the same name.
	vars map[string]string
}

// unresolvedOnAssertOnlyStep returns the unresolved names on an ASSERT-ONLY step that the host
// says no mode or scope can supply. Those assertions can never run, and they must not be
// delivered as a skip: a check that cannot run is not a check that passed.
// A mutating step is exempt — its scope may legitimately supply the name elsewhere, so it skips.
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
// VerbResolver seam. The `retry:` loop wraps the verb dispatch when requested.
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
	// accumulate substitutions. The env overlays the ${HOST:…} addresses and the scenario's STEP_ID onto the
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
		// assertion can never run, so it FAILS: a SKIP would report a check that cannot run as one
		// that passed.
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

	timeout, err := Timeout(expanded.Timeout)
	if err != nil {
		result.Status, result.Message = spec.StatusFail, err.Error()
		return settle()
	}
	// Verb dispatch, wrapped in the `retry:` loop when requested.
	dispatch := func() CheckResult {
		return attempt(ctx, timeout, func(ctx context.Context) CheckResult {
			// A run step acts on its venue (D-VERB-5); a check's verb observes.
			if expanded.Run != "" {
				return CheckResult{CheckResult: runAct(ctx, pc, &expanded)}
			}
			var dr CheckResult
			switch out, ok, err := pc.Verbs().RunVerb(ctx, &expanded); {
			case err != nil:
				dr.Status, dr.Message = spec.StatusFail, err.Error()
			case !ok:
				dr.Status, dr.Message = spec.StatusSkip, fmt.Sprintf("unknown verb %q", kind)
			default:
				dr.CheckResult = Judge(&expanded, out)
			}
			return dr
		})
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

// RunPlan executes the flat plan in a spec.LabelDescriptionSet (already collected +
// include-expanded + overlay-merged) against the plan context, returning per-step results.
//
// The context's mode selects which steps execute: VerifyOnly (check live / box) runs check:
// and harness_check: only; provision-and-verify (default) runs every step in order. Harness
// steps route to the grader; run and check dispatch through RunOne.
func RunPlan(ctx context.Context, pc PlanContext, set *spec.LabelDescriptionSet, strict bool) []spec.StepResult {
	if set == nil {
		return nil
	}
	// A single member: the one walk (planrun_staged.go).
	return RunPlanStaged(ctx, []MemberRun{{Runner: pc, Set: set}}, false, strict)
}

// runUnit executes one plan step and returns its result.
func runUnit(ctx context.Context, pc PlanContext, fs flatStep, stepCtx *ScenarioContext, stepID string, strict bool) spec.StepResult {
	step := fs.step
	sr := spec.StepResult{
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
			timeout, err := Timeout(step.Timeout)
			if err != nil {
				sr.Result = spec.CheckResult{Status: spec.StatusFail, Message: err.Error(), Verb: "harness"}
				return sr
			}
			// The engine CheckResult carries the DeadlineExceeded flag the retry loop reads; the
			// spec.StepResult wire field carries the embedded spec.CheckResult only.
			sr.Result = attempt(ctx, timeout, func(ctx context.Context) CheckResult {
				return g.Grade(ctx, GraderRequest{
					Description: fs.desc,
					Keyword:     string(KeywordOf(&step)),
					Text:        step.KeywordText(),
					ReadOnly:    !step.Mutates(),
				})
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
	// RunOne returns the engine CheckResult (with DeadlineExceeded); the spec.StepResult wire field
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

// defaultTimeout is the `timeout` of a step or a pull command that writes none (#StepFields, #PullAlt).
const defaultTimeout = 60 * time.Second

// Timeout is the duration a written `timeout` gives, and the default for an empty one.
func Timeout(written string) (time.Duration, error) {
	if written == "" {
		return defaultTimeout, nil
	}
	timeout, err := time.ParseDuration(written)
	if err == nil && timeout <= 0 {
		err = errors.New("it is not above zero")
	}
	if err != nil {
		return 0, fmt.Errorf("invalid timeout %q: %w", written, err)
	}
	return timeout, nil
}

// attempt is one try of a step under its timeout (D-PROTO-8). A try whose context ended did not finish, so what it
// returned is no evidence: a verb of this process whose context is cancelled returns whatever it computed. The message
// says whether the step's own timeout ended it or its caller did, which may be a step that runs this one.
func attempt(ctx context.Context, timeout time.Duration, try func(context.Context) CheckResult) CheckResult {
	own := fmt.Errorf("a step's timeout of %s", timeout)
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, own)
	defer cancel()
	result := try(ctx)
	if ctx.Err() == nil {
		return result
	}
	why := fmt.Sprintf("the step was cancelled before it ended: %v", context.Cause(ctx))
	if errors.Is(context.Cause(ctx), own) {
		result.DeadlineExceeded = true
		why = fmt.Sprintf("the step ran into its timeout of %s: it did not crash. One that needs longer declares a longer `timeout:`.", timeout)
	}
	result.Status = spec.StatusFail
	result.Message = strings.TrimSpace(result.Message + "\n" + why)
	return result
}

// accountOf is the account a run step acts as (D-IR-8): its run_as, else the one of its scope, which is `system` for a
// step of a candy that writes none. An empty one is the venue's user.
func accountOf(step *spec.Step) spec.Account {
	system := step.Scope == "system" || step.Scope == "" && strings.HasPrefix(step.Origin, "candy:")
	if step.RunAs == "" && system {
		return "root"
	}
	return spec.Account(step.RunAs)
}

// runAct runs a run step's command on its venue, as the account it names, under its guard. A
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
		_, stderr, exit, rerr := specexec.RunCaptureAs(ctx, exec, RenderWriteScript(step.Render.Out, body), accountOf(step))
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
	if step.Background {
		script = "( " + script + " ) </dev/null >/dev/null 2>&1 &"
	}
	stdout, stderr, exit, err := specexec.RunCaptureAs(ctx, exec, script, accountOf(step))
	if err != nil {
		return spec.CheckResult{Status: spec.StatusFail, Message: "run: " + err.Error()}
	}
	return Judge(step, spec.CheckOutput{ExitStatus: exit, Stdout: stdout, Stderr: stderr})
}
