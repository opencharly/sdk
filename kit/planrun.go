package kit

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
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

// GraderRequest is the agent grader's input for one agent-run:/agent-check: step.
type GraderRequest struct {
	Description string
	Keyword     string
	Text        string
	// ReadOnly is true for agent-check: (assessment only), false for agent-run: (may mutate).
	ReadOnly bool
}

// StepGrader judges an agent step (agent-run:/agent-check:). The host impl spawns the
// configured kind:agent CLI to probe the live target and return a pass/fail verdict; nil
// when no grader is bound (agent steps then advisory-skip, or fail under strict).
type StepGrader interface {
	Grade(ctx context.Context, req GraderRequest) CheckResult
}

// VerbResolver is the verb-dispatch seam — the ONE thing the walk needs from the core
// provider registry. The core impl resolves the op's verb word and runs it (in-proc
// CheckVerbProvider fast path or out-of-process Invoke envelope), threading the live host
// CheckContext it owns; the walk never sees a provider type or the registry.
// VerbResolver's methods return spec.CheckResult (not the richer kit.CheckResult) — FLOOR-SLIM
// Unit 4: the host-side implementer (charly's hostVerbResolver) dispatches through the
// core-only provider registry down to package-main's own CheckVerbProvider family, which never
// sets DeadlineExceeded (an engine-internal retry signal kit's OWN dispatch loop, below, stamps
// AFTER the verb call returns) — so the interface boundary needs only the wire-portable base.
type VerbResolver interface {
	// RunVerb resolves op's verb word and runs it, returning (result, true). (_, false)
	// means no such verb is registered — the walk reports the op as an unknown-verb skip.
	RunVerb(ctx context.Context, op *spec.Step) (spec.CheckResult, bool)
	// RunProvisionAct runs a do:act state-provision verb's act (create/configure) and
	// returns (result, true). (_, false) means the verb has no act path — the walk falls
	// through to the assert dispatch (the handler IS the act for action verbs).
	RunProvisionAct(ctx context.Context, op *spec.Step, verb string) (spec.CheckResult, bool)
}

// PlanContext is the host-driver surface the plan walk consumes. The core *Runner implements
// it; a plugin running a plan in-proc supplies its own impl. Every method is kind-blind — no
// concrete kind, no provider word crosses this interface (spec.ExecContext is a plain
// vocabulary type; the grammar that consults it stays core behind ContextSkipReason /
// EffectiveDo).
type PlanContext interface {
	// Distros is the image's distro tag list, for the exclude_distros: skip.
	Distros() []string
	// Mode selects RunModeLive vs RunModeBox routing.
	Mode() RunMode
	// VerifyOnly restricts a plan walk to idempotent verify steps (check:/agent-check:),
	// skipping mutating steps (run:/agent-run:) — the check live / check box mode.
	VerifyOnly() bool
	// BedActions lets a verify-only walk EXECUTE the deployment's own run: steps — a bed's
	// actions, the plan's Deploy section — in authored order between its checks. Only
	// `charly check run`'s live stage on a disposable bed sets it (#CheckRunRequest
	// bed_actions, D-DEP-3); the Candy/Box install timeline stays skipped either way.
	BedActions() bool
	// SkipDeterministicRun skips deterministic run: install-timeline steps while still
	// running check:/agent-check: and the agent-graded agent-run: — the feature-run mode.
	SkipDeterministicRun() bool
	// ContextSkipReason returns a non-empty skip message when the op's effective execution
	// context is not active in the current mode (box→build, live→runtime); "" means the op
	// runs. Wraps the core VerbCatalog grammar so ExecContext never crosses this seam.
	ContextSkipReason(op *spec.Step) string
	// EffectiveDo resolves the op's do-mode (the keyword-stamped intentDo, else the verb's
	// VerbCatalog default, else DoAssert). Wraps the core grammar.
	EffectiveDo(op *spec.Step) spec.DoMode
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
	Grader() StepGrader
}

// LabeledDescription + LabelDescriptionSet are CUE-sourced in spec (boxmetadata.cue, P2B, #60)
// and ALIASED here — spec.BoxMetadata.Description contains a *LabelDescriptionSet and spec sits
// below kit, so containment forces them down to spec (like VolumeMount → spec). Consumers keep
// using kit.LabelDescriptionSet / kit.LabeledDescription unchanged; the IsEmpty method lives in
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

// assertOnlyOp reports whether the walk stamped op as an ASSERT step. The stamp comes from the
// STEP KEYWORD (StepDoMode: `run:` → act, `check:` → assert, `agent-*` → instruct), which is
// exactly the distinction this needs. Deliberately the STAMP and not the resolved do-mode: the
// resolved mode falls back to the verb catalog, which answers for the verb rather than for the
// step the author wrote — and a `check:` may legitimately drive an act-natured verb.
//
// An empty stamp means the caller did not come through the walk, so the step kind is unknown:
// the walk then does not change that caller's verdict.
func assertOnlyOp(op *spec.Step) bool {
	return op.IntentDo == string(spec.DoAssert)
}

// unresolvedOnAssertOnlyStep returns the unresolved names on an ASSERT-ONLY step that the host
// says no mode or scope can supply. Those assertions can never run, and they must not be
// delivered as a skip: a check that cannot run is not a check that passed (opencharly/charly#865).
// A mutating step is exempt — its scope may legitimately supply the name elsewhere, which is the
// skip the walk has always taken.
func unresolvedOnAssertOnlyStep(pc PlanContext, op *spec.Step, missing []string) []string {
	if !assertOnlyOp(op) {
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

// runOne is RunOne with the declaring candy's `var:` map (candyVars). A step's ${NAME} is
// substituted from that map together with the host's env, and the same values reach the
// step's process environment through the data channel, so a step reads its candy's `var:`
// either way — as the install timeline it checks did (the build's ENV, a host install's
// export). The precedence between the candy's values, the host's and the step's own env: is
// stated once, in stepenv.go.
//
//nolint:gocyclo // verb dispatch router with venue-swap and eventually: retry wrapper; branching is essential to the execution model
func runOne(ctx context.Context, pc PlanContext, c *spec.Step, candyVars map[string]string) CheckResult {
	start := time.Now()
	kind, err := c.Kind()
	result := CheckResult{CheckResult: spec.CheckResult{Op: c, Verb: kind}}
	settle := func() CheckResult {
		result.Elapsed = time.Since(start)
		result.Attempts = 1
		result.TotalElapsed = result.Elapsed
		return result
	}
	if err != nil {
		result.Status = StatusFail
		result.Message = err.Error()
		return settle()
	}
	if c.Skip {
		result.Status = StatusSkip
		result.Message = "skip: true"
		return settle()
	}
	// exclude_distros: skip when any image distro tag intersects the exclusion list.
	if len(c.ExcludeDistros) > 0 {
		for _, imgTag := range pc.Distros() {
			if slices.Contains(c.ExcludeDistros, imgTag) {
				result.Status = StatusSkip
				result.Message = fmt.Sprintf("excluded on distro %q", imgTag)
				return settle()
			}
		}
	}
	// Context-vs-mode skip (the core VerbCatalog grammar, via the seam).
	if reason := pc.ContextSkipReason(c); reason != "" {
		result.Status = StatusSkip
		result.Message = reason
		return settle()
	}
	// Per-step VENUE dispatch — swap executor + resolver + image for this check only.
	if restore, failReason := pc.SwapVenue(c); failReason != "" {
		result.Status = StatusFail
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
	// The DATA channel: the host's exported values reach the step's PROCESS ENVIRONMENT.
	// It runs AFTER the text expansion, because the two channels are different by
	// construction — the text channel substitutes a value into the step's TEXT (where the
	// shell re-parses it), and this one puts the value in the step's ENV (where the
	// command verb applies it as a shell-QUOTED export, so it arrives as one word). It
	// carries the step's candy `var:` map overlaid by the values of a host that implements
	// the optional StepEnvExporter seam; a step with neither exports nothing.
	//
	// The step's own `env:` wins on a name collision, and the map is COPIED: `expanded`
	// is a struct copy that SHARES the Op's Env map, so mutating it in place would leak
	// one run's values into the next run of the same plan.
	var hostStepEnv map[string]string
	if ex, ok := pc.(StepEnvExporter); ok {
		hostStepEnv = ex.StepEnv()
	}
	var stepEnvRejected []string
	expanded.Env, stepEnvRejected = MergeStepEnv(expanded.Env, withCandyVars(candyVars, hostStepEnv))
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
			result.Status = StatusFail
			result.Message = fmt.Sprintf("peer unreachable — unresolved cross-deployment variable(s): %s", strings.Join(hostMissing, ", "))
		} else if dead := unresolvedOnAssertOnlyStep(pc, c, missing); len(dead) > 0 {
			result.Status = StatusFail
			result.Message = fmt.Sprintf("assertion is DEAD — an assert-only step resolves only the runner's auto-exported variables, so these names can never resolve here: %s", strings.Join(dead, ", "))
		} else {
			result.Status = StatusSkip
			result.Message = fmt.Sprintf("unresolved variables: %s", strings.Join(missing, ", "))
		}
		return settle()
	}

	// Verb dispatch, wrapped in the `eventually:` retry when requested.
	dispatch := func() CheckResult {
		// Per-probe never-hang: bound THIS attempt so a wedged probe is cancelled individually
		// and the pass continues. RunWithEventually calls dispatch once per attempt, so each
		// retry gets a FRESH bound; the author's timeout:/eventually: operate inside it.
		neverHang := pc.ProbeNeverHang(&expanded)
		ctx, cancel := context.WithTimeout(ctx, neverHang)
		defer cancel()
		var dr CheckResult
		// do-mode branch: a do:act state-provision verb executes its create/configure. Action
		// verbs (command/http/dbus/cdp/…) act in their own handler, so do:act there falls
		// through to the assert dispatch below (the handler IS the act).
		//
		// The act's result goes through the SAME never-hang verdict as every other verb: the
		// do:act branch used to RETURN here, skipping the deadline check below entirely, so a
		// provision act killed by its own ceiling reported whatever it returned and carried no
		// kill annotation at all. One mechanism, one verdict.
		acted := false
		if pc.EffectiveDo(&expanded) == spec.DoAct {
			if act, ok := pc.Verbs().RunProvisionAct(ctx, &expanded, kind); ok {
				dr.CheckResult = act
				acted = true
			}
		}
		if !acted {
			if vr, ok := pc.Verbs().RunVerb(ctx, &expanded); ok {
				dr.CheckResult = vr
			} else {
				dr.Status = StatusSkip
				dr.Message = fmt.Sprintf("unknown verb %q", kind)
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
			dr.Status = StatusFail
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

	result = RunWithEventually(ctx, &expanded, dispatch)
	// DISCLOSE what the data channel could not export. A name the shell cannot export
	// (the check engine's `HOST_PORT:6379` vocabulary is not the shell's) would
	// otherwise vanish, and a value that vanishes SILENTLY reads exactly like a host that
	// never supplied it. A NOTE, never a verdict: the step itself still ran.
	if note := StepEnvRejectionNote(stepEnvRejected); note != "" {
		if result.Message == "" {
			result.Message = note
		} else {
			result.Message += "\n" + note
		}
	}
	result.Op = c
	result.Verb = kind
	result.Elapsed = time.Since(start)
	// RunWithEventually sets TotalElapsed relative to its own start; prefer that for
	// multi-attempt cases. For single-attempt, Elapsed ≈ TotalElapsed.
	if result.TotalElapsed == 0 {
		result.TotalElapsed = result.Elapsed
	}
	return result
}

// RunPlan executes the flat plan in a LabelDescriptionSet (already collected +
// include-expanded + overlay-merged) against the plan context, returning per-step results.
//
// The context's mode selects which steps execute: VerifyOnly (check live / box) runs
// check:/agent-check: only; provision-and-verify (default) runs every step in order.
// include: steps never reach here (expanded at collect time); a residual one is a no-op skip.
// Agent steps route to the grader; run/check stamp the keyword-derived do-mode and dispatch
// through RunOne.
//
// Stage-aware (Cutover C task 5): when any step of the plan carries a `stage:`
// modifier, RunPlan groups steps by stage and executes the stage groups in
// first-seen order (a single-member bed delegates to the same engine the
// multi-member walk uses — one canonical walk, R3). Without stages: today's
// sequential in-authored-order walk.
func RunPlan(ctx context.Context, pc PlanContext, set *LabelDescriptionSet, strict bool) []StepResult {
	if set == nil {
		return nil
	}
	// A single-member plan: delegate to the canonical staged walk (stages group
	// in first-seen order when present; sequential authored order otherwise).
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

	// include: steps were spliced at collect time — a residual one is a no-op.
	if step.IsInclude() {
		sr.Result = spec.CheckResult{Status: StatusSkip, Message: "include expanded at collect time"}
		return sr
	}

	// VerifyOnly: skip mutating steps (run:/agent-run:) -- except a bed's own actions in a
	// bed-actions run, which execute in authored order (D-VERB-1: the one step that
	// changes state is a run: step; D-DEP-3: a disposable bed authorizes it).
	if pc.VerifyOnly() && step.Mutates() && (!pc.BedActions() || !fs.bed) {
		sr.Result = spec.CheckResult{Status: StatusSkip, Message: "skipped — verify-only mode (mutating step)"}
		return sr
	}

	// feature-run (ADE acceptance "Run"): skip the DETERMINISTIC run: install-timeline steps
	// (Mutates but not an agent step). The install ran at image-build; re-executing it against
	// a built/deployed target is redundant and fails for build-context steps.
	if pc.SkipDeterministicRun() && step.Mutates() && !step.IsAgent() {
		sr.Result = spec.CheckResult{Status: StatusSkip, Message: "skipped — run: install-timeline step (feature-run verifies, does not re-install)"}
		return sr
	}

	// Agent steps route to the grader (read-only for agent-check).
	if step.IsAgent() {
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
		status := StatusSkip
		msg := "agent step (no grader bound)"
		if strict {
			status = StatusFail
			msg = "agent step (no grader bound) — strict mode"
		}
		sr.Result = spec.CheckResult{Status: status, Message: msg, Verb: "agent"}
		return sr
	}

	// run:/check: — stamp the keyword-derived do-mode + the owning entity's origin, then
	// dispatch to RunOne. The per-step Op.Origin is NOT baked into the OCI label, so it MUST be
	// re-stamped here from the flattened group origin — RunOne consumers rely on it.
	op := step.Op
	op.Origin = fs.origin
	op.IntentDo = string(StepDoMode(&step))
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
