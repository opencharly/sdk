package kit

import (
	"regexp"
	"sort"
	"strings"
)

// stepenv.go — the DATA channel: a host's resolved values reach a command step's PROCESS
// ENVIRONMENT as data, never as shell source.
//
// The TEXT channel (ExpandOpVars) substitutes a value into a step's command TEXT, and the
// shell then PARSES that text — so a value that is DATA becomes SOURCE (a `$(…)` inside a
// value EXECUTES). The environment is the other channel: a value delivered as an environment
// variable is DATA, because the shell never re-parses the result of an expansion. A host
// that resolves values a step should SEE (not interpolate) hands them to the walk through
// the seam below, and the walk hands them to the verb as its environment — which the command verb applies
// as a shell-QUOTED export, so the value arrives as one word no matter what it contains.
//
// Precedence: in both channels the host's values beat the step's candy `var:`
// (LabeledDescription.Vars, runOne). The host's map holds the resolved deployment and the operator's own --var, and the
// walk cannot tell one from the other, so the candy's declaration is the default under both.

// StepEnvExporter is the OPTIONAL seam a host implements to hand the plan walk the values a
// step's PROCESS ENVIRONMENT should carry.
//
// It is deliberately NOT a method on PlanContext: that interface is public and its
// implementors live outside this repository, so a new method would break every consumer of
// the kit. A host that does not implement it exports none of its own values; the walk still
// exports each step's candy `var:` map, which rides the step's description (runOne).
type StepEnvExporter interface {
	// StepEnv returns the values a step's process environment carries. The map is
	// READ-ONLY: the walk copies what it needs and never mutates the map it is given.
	StepEnv() map[string]string
}

// stepEnvNamePattern is the set of names a shell can export: a letter or underscore first,
// then letters, digits and underscores. A name outside it is NOT exportable —
// `export HOST_PORT:6379='v'` is a shell SYNTAX ERROR that would fail the whole step — and
// the check engine's own vocabulary (`HOST_PORT:6379`-style keys) is not the shell's.
var stepEnvNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ExportableEnv returns the values a shell can export, and the names it cannot, sorted, so the
// caller can disclose them: a value that vanishes silently reads exactly like a host that
// never supplied it.
func ExportableEnv(exported map[string]string) (map[string]string, []string) {
	out := make(map[string]string, len(exported))
	var rejected []string
	for k, v := range exported {
		if !stepEnvNamePattern.MatchString(k) {
			rejected = append(rejected, k)
			continue
		}
		out[k] = v
	}
	sort.Strings(rejected)
	return out, rejected
}

// StepEnvRejectionNote renders the names the data channel could not export, so a value the
// host handed over is never lost SILENTLY. It is a NOTE, not a verdict: a name the shell
// cannot export is a host-vocabulary mismatch (the check engine's `HOST_PORT:6379` keys are
// not the shell's), and the step itself still runs.
func StepEnvRejectionNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "not exported (not a valid shell identifier): " + strings.Join(names, ", ")
}
