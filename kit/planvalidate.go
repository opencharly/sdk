package kit

import (
	"fmt"
	"strings"

	"github.com/opencharly/spec/spec"
)

// planvalidate.go — ValidatePlanSteps, the SHARED static plan-block validator
// (P12a: relocated from charly/plan_validate.go). It lives here — not
// candy/plugin-check — because the externalized validators `charly box validate`
// (candy/plugin-box) and the check/feature surfaces call it directly, so it must be
// reachable without importing a plugin candy. One copy, R3.
//
//   - description non-empty
//   - every step has exactly one keyword (StepKind())
//
// Returns a list of human-readable error strings (empty if OK).
func ValidatePlanSteps(desc string, plan []spec.Step, eid string) []string {
	var errs []string
	if strings.TrimSpace(desc) == "" {
		errs = append(errs, fmt.Sprintf("%s: description is empty", eid))
	}
	for i := range plan {
		step := plan[i]
		if _, err := step.StepKind(); err != nil {
			errs = append(errs, fmt.Sprintf("%s: step %d: %v", eid, i, err))
		}
	}
	return errs
}
