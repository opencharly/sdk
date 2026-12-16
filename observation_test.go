package sdk

import (
	"errors"
	"testing"

	"github.com/opencharly/spec/spec"
)

// D-ROLE-5: a verb's observation is what it saw, and carries no verdict of the step's matchers.
func TestObservation(t *testing.T) {
	wanted := 2
	step := &spec.Step{ExitStatus: &wanted, Stdout: &spec.Matcher{Op: "contains", Text: "absent"}}
	for _, c := range []struct {
		name   string
		runErr error
		exit   int
		stderr string
	}{
		{"ran", nil, 0, ""},
		{"failed", errors.New("no display"), 1, "no display"},
	} {
		got := Observation("out", c.runErr, step, false)
		if got.ExitStatus != c.exit || got.Stderr != c.stderr || got.Stdout != "out" {
			t.Errorf("%s: observed %+v", c.name, got)
		}
	}
}
