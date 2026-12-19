package stepkit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// D-ROLE-5: the step's modifiers and matchers are applied to one observation.
func TestJudge(t *testing.T) {
	two, three := 2, 3
	want := spec.Matcher{Op: "contains", Text: "ready"}
	for _, c := range []struct {
		name   string
		step   spec.Step
		out    spec.CheckOutput
		status spec.Status
	}{
		{"zero exit passes", spec.Step{}, spec.CheckOutput{Stdout: "ok"}, spec.StatusPass},
		{"non-zero exit fails", spec.Step{}, spec.CheckOutput{ExitStatus: 1}, spec.StatusFail},
		{"the wanted exit passes", spec.Step{ExitStatus: &two}, spec.CheckOutput{ExitStatus: 2}, spec.StatusPass},
		{"expect_non_zero takes any failure", spec.Step{ExpectNonZero: true}, spec.CheckOutput{ExitStatus: 7}, spec.StatusPass},
		{"expect_non_zero refuses success", spec.Step{ExpectNonZero: true}, spec.CheckOutput{}, spec.StatusFail},
		{"skip_exit skips", spec.Step{SkipExit: &three}, spec.CheckOutput{ExitStatus: 3}, spec.StatusSkip},
		{"stdout matches", spec.Step{Stdout: &want}, spec.CheckOutput{Stdout: "ready"}, spec.StatusPass},
		{"stderr mismatches", spec.Step{Stderr: &want}, spec.CheckOutput{Stderr: "no"}, spec.StatusFail},
	} {
		if got := Judge(&c.step, c.out); got.Status != c.status {
			t.Errorf("%s: %v %q, want %v", c.name, got.Status, got.Message, c.status)
		}
	}
}
