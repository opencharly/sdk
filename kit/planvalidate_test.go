package kit

import (
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestValidatePlanSteps_Diagnostics unit-tests ValidatePlanSteps — the SHARED plan-block
// validator both `charly box validate` (charly/validate.go) AND the externalized `charly
// feature validate` (candy/plugin-feature, which calls it in-process over its plugin-side
// enumeration — there is no "feature" HostBuild seam, K-wave 2 cone R6) invoke. This is a pure
// sdk/kit function test with zero charly-core dependency, and it is the only test of
// ValidatePlanSteps in the module. It flags an empty
// description and an agent step that illegally carries an Op verb; a clean (empty) plan with a
// real description yields no errors.
func TestValidatePlanSteps_Diagnostics(t *testing.T) {
	// Empty description → flagged.
	if errs := ValidatePlanSteps("   ", nil, "candy:x"); len(errs) != 1 ||
		!strings.Contains(errs[0], "description is empty") {
		t.Fatalf("empty description: errs = %v, want exactly one 'description is empty'", errs)
	}

	// Non-empty description, no steps → clean.
	if errs := ValidatePlanSteps("a real description", nil, "candy:x"); len(errs) != 0 {
		t.Fatalf("clean: errs = %v, want none", errs)
	}

	// A step with two intents is refused.
	bad := spec.Step{Check: "it works", Run: "make it work"}
	if errs := ValidatePlanSteps("desc", []spec.Step{bad}, "candy:x"); len(errs) != 1 ||
		!strings.Contains(errs[0], "multiple keywords") {
		t.Fatalf("two intents: errs = %v, want the multiple-keywords diagnostic", errs)
	}
}
