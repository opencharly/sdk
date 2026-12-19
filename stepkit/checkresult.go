package stepkit

import (
	"github.com/opencharly/spec/spec"
)

// CheckResult is the engine's record of running a single check: the verb's verdict
// (Status/Message/CapturedValue — the same three fields a verb returns as a Result) plus
// the engine bookkeeping a Result does not carry (which Step ran, its Verb, and the timing /
// retry accounting). The dispatch boundary builds a CheckResult from a verb's Result by
// stamping Step/Verb/Elapsed.
//
// Attempts counts the tries (1 for a check that ran once). TotalElapsed spans all of them and
// equals Elapsed for a single try.
// Reporters surface these when Attempts>1 so slow startup paths are visible ("PASS in 5
// attempts over 12.3s").
//
// The wire-envelope split: every field above is spec.CheckResult (CUE-sourced,
// spec/schema/checkresult.cue), EMBEDDED here. The ONE exception is
// DeadlineExceeded (below): `json:"-"` (keep-in-Go, drop-from-wire) has no
// gengotypes construct, so it is hand-written. charly core's registry-coupled floor files (provider.go,
// provider_verb.go, verb_builtins.go, unified_targets.go, provider_checkenv.go) reference
// spec.CheckResult DIRECTLY (they never touch DeadlineExceeded) — no sdk/kit import.
// Field-promotion means a `.Status`/`.Verb`/`.Message`/`.Elapsed`/
// `.Attempts`/`.TotalElapsed`/`.CapturedValue` selector expression works on a CheckResult
// directly; only a composite LITERAL naming one of those fields must nest it under the embedded field name
// (`CheckResult{CheckResult: spec.CheckResult{Status: ...}, ...}`) — Go does not promote
// embedded-struct field names into a literal key position.
//
// The wire keys are snake_case (step/verb/status/message/elapsed/…) in `--format json`/TAP
// output; spec/schema/checkresult.cue defines them.
type CheckResult struct {
	spec.CheckResult

	// DeadlineExceeded marks a result whose probe was killed by hitting its OWN
	// per-attempt deadline (ProbeNeverHang), NOT an external infra interruption. The
	// group-kill in exec.RunCaptureCmd (spec/exec/deploy_executor.go) surfaces the deadline SIGKILL as a signal-kill, so
	// without this flag the killed-probe retry (probeWasKilled) would futilely re-run a
	// probe that will only re-hang and re-hit the same deadline. An authoritative
	// "too slow" failure — never retried. NEVER crosses the wire (see above).
	DeadlineExceeded bool `json:"-"`
}
