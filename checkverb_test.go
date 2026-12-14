package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/opencharly/spec/spec"
)

// D-ROLE-5: a verb's reply is what it observed, and carries no verdict of the step's matchers.
func TestObservationReply(t *testing.T) {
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
		reply, err := Observation("out", c.runErr, step, false)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var got spec.CheckOutput
		if err := json.Unmarshal(reply.GetResultJson(), &got); err != nil {
			t.Fatalf("%s: decode %s: %v", c.name, reply.GetResultJson(), err)
		}
		if got.ExitStatus != c.exit || got.Stderr != c.stderr || got.Stdout != "out" {
			t.Errorf("%s: observed %+v", c.name, got)
		}
	}
}
