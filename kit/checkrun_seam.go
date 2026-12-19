package kit

// checkrun_seam.go — the check-run REPLY wire types, aliased from the spec contract module.
// Both the request (spec.CheckRunRequest) AND the reply envelope (CheckRunReply / spec.StepResult /
// StepPass) are CUE-sourced in spec/schema/checkresult.cue (#CheckRunReply / #StepResult /
// #StepPass), generated into spec/spec/cue_types_gen.go (the `optional=nillable` marker emits
// the Passthrough / Score pointers). The SDD wire-mandate exception is EXACTLY
// stepkit.CheckResult's engine-internal `DeadlineExceeded bool json:"-"` (gengotypes cannot emit
// json:"-"), the one field with no gengotypes equivalent: the reply wire form carries the
// spec.CheckResult fields only and the DeadlineExceeded flag lives on stepkit.CheckResult,
// dropped at the spec.StepResult boundary — byte-identical output, R3.
// kit aliases each reply type here so a candy names kit.CheckRunReply / kit.StepPass. The reply
// carries []spec.StepResult VERBATIM so the plugin reuses the kit formatters
// (FormatStepResults*) with byte-parity across every --format. command:check
// (candy/plugin-check) runs every mode plugin-side and returns this reply, which the plugin
// formats + tallies into an exit code.

import "github.com/opencharly/spec/spec"

// CheckRunReply is the host-resolved result of a check-run. Aliased to spec.CheckRunReply (the
// body lives there).
type CheckRunReply = spec.CheckRunReply

// StepPass is the verbatim stdout/stderr/exit-code of a host-delegated guest sub-invocation.
// Aliased to spec.StepPass (the body lives there).
type StepPass = spec.StepPass
