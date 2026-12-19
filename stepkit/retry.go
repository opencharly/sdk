package stepkit

import (
	"context"
	"fmt"
	"strings"
	"time"

	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/report"
	"github.com/opencharly/spec/spec"
)

// killedProbeRetries bounds automatic re-attempts of a probe KILLED before it could
// produce a result (a per-attempt-deadline SIGKILL under a transient host-load spike,
// OOM). Rides out a compile-burst spike that starves ONE probe; a SUSTAINED-saturation
// host exhausts the retries and fails loudly (never an infinite retry). NOT retry-on-flake
// (R4): only an infra INTERRUPTION (never-completed probe) is re-run — a probe that RAN and
// returned a real exit is authoritative and never retried here.
const killedProbeRetries = 3

// killedProbeRetryInterval is a var (not const) so tests can shrink it; production value
// rides out a transient compile-burst spike (a few seconds) without a long tail.
var killedProbeRetryInterval = 3 * time.Second

// probeWasKilled reports whether a CheckResult reflects a probe terminated by a signal
// before completing (vs a probe that ran and failed). Keyed on the shared marker
// runCaptureCmd stamps into the signal-kill error (deploy_executor.go, R3).
func probeWasKilled(r CheckResult) bool {
	// A probe killed by hitting its OWN per-attempt deadline (DeadlineExceeded, set in
	// runOne's dispatch closure) is an authoritative "too slow" failure, NOT an infra
	// interruption — re-running it just re-hangs to the same deadline. Only an EXTERNAL
	// signal-kill (host OOM/load, ctx not deadline-exceeded) is a retryable interruption.
	return r.Status == spec.StatusFail && strings.Contains(r.Message, specexec.SignalKillErrMarker) && !r.DeadlineExceeded
}

// RunWithRetry wraps a per-check verb handler in a retry loop when the check declares
// `retry:`. The handler is called with no arguments — it closes over the
// check, runner, and context.
//
// Semantics:
//
//   - until:    how long to keep trying; attempt: how many times; stall: how many tries may
//     pass no more than the best before them. Any one alone bounds the loop.
//   - interval: the wait between attempts, 2s when unset and never longer than until.
//   - PASS semantics: the FIRST attempt that returns spec.StatusPass wins; its
//     stdout/captures/message are what propagate.
//   - FAIL semantics: the LAST attempt before deadline is returned, ensuring authors see the
//     most recent failure detail rather than a stale first-attempt error.
//   - SKIP semantics: treated the same as FAIL for retry purposes — skips aren't actionable
//     to retry against.
//
// Variable expansion: the handler re-runs from the same expanded check each attempt. The
// caller must expand variables BEFORE calling RunWithRetry — re-expansion per attempt
// would re-evaluate ${CAPTURED:name} mid-run, which is unwanted (captures record on PASS
// only, and pre-pass attempts wouldn't see their own future capture).
//
// Context: RunWithRetry honours ctx.Deadline / ctx.Done — a canceled context
// short-circuits the loop with the last attempt's result.
func RunWithRetry(ctx context.Context, check *spec.Step, handler func() CheckResult) CheckResult {
	if check == nil || check.Retry == nil {
		result := handler()
		// A probe KILLED before completing produced NO real result — re-attempt it a
		// bounded number of times so a transient load spike that starves one probe does
		// not spuriously fail the check (the 2026-07 check-box "exit -1" under load). A
		// probe that RAN and failed is NOT retried here (that is the author's `eventually:`).
		// NOTE (R44): a podman container-SETUP infra failure is deliberately NOT retried —
		// Option A (the persistent-container box-mode) removes the O(N) setup contention at
		// the root, so a residual setup failure is RARE and MEANINGFUL: it is classified INFRA
		// and surfaced LOUDLY (the infra exit class, never checks-failed), never absorbed by a
		// retry that would hide it (the concurrency mandate wants infra events visible).
		for attempt := 1; attempt <= killedProbeRetries && probeWasKilled(result); attempt++ {
			select {
			case <-ctx.Done():
				return result
			case <-time.After(killedProbeRetryInterval):
			}
			result = handler()
			result.Attempts = attempt + 1
		}
		if result.Attempts == 0 {
			result.Attempts = 1
		}
		if result.TotalElapsed == 0 {
			result.TotalElapsed = result.Elapsed
		}
		return result
	}

	// D-VERB-5: a check's retry: names how long to keep trying (until), how many times
	// (attempt) and how long to wait in between (interval).
	invalid := func(key, value string, err error) CheckResult {
		return CheckResult{CheckResult: spec.CheckResult{
			Step:    check,
			Status:  spec.StatusFail,
			Message: fmt.Sprintf("invalid retry %s %q: %v", key, value, err),
		}}
	}
	var deadlineD time.Duration
	if check.Retry.Until != "" {
		d, err := time.ParseDuration(check.Retry.Until)
		if err != nil {
			return invalid("until", check.Retry.Until, err)
		}
		deadlineD = d
	}
	interval := 2 * time.Second // #Retry.interval's default
	if check.Retry.Interval != "" {
		d, err := time.ParseDuration(check.Retry.Interval)
		if err != nil {
			return invalid("interval", check.Retry.Interval, err)
		}
		interval = d
	}
	limit := int(check.Retry.Attempt)
	// A single check scores nothing until it passes, so no try after the first beats an
	// earlier one: stall: N ends the check after the first try and N more (D-VERB-3).
	if stall := int(check.Retry.Stall); stall > 0 && (limit == 0 || stall+1 < limit) {
		limit = stall + 1
	}
	if deadlineD == 0 && limit == 0 {
		return invalid("until", "", fmt.Errorf("retry names no bound; write until, attempt or stall"))
	}
	if deadlineD > 0 && interval > deadlineD {
		// Author error — defensive clamp so the loop at least runs once.
		interval = deadlineD
	}

	start := time.Now()
	deadline := start.Add(deadlineD)

	var last CheckResult
	attempts := 0
	for {
		attempts++
		last = handler()
		last.Attempts = attempts
		last.TotalElapsed = time.Since(start)
		if last.Status == spec.StatusPass {
			return last
		}
		if (limit > 0 && attempts >= limit) || (deadlineD > 0 && time.Now().Add(interval).After(deadline)) {
			// Next sleep would cross the deadline — return the last attempt's result as the
			// final outcome.
			last.Status = spec.StatusFail
			if last.Message == "" {
				last.Message = fmt.Sprintf("did not pass in %d attempt%s over %s",
					attempts, report.Plural(attempts), last.TotalElapsed.Round(time.Millisecond))
			} else {
				last.Message = fmt.Sprintf("%s (after %d attempt%s over %s)",
					last.Message, attempts, report.Plural(attempts), last.TotalElapsed.Round(time.Millisecond))
			}
			return last
		}
		select {
		case <-ctx.Done():
			last.Status = spec.StatusFail
			last.Message = fmt.Sprintf("context canceled during retry: %v", ctx.Err())
			return last
		case <-time.After(interval):
		}
	}
}
