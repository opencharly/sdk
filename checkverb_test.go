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

// opencharly/charly#780's guarantee survives the step-form cutover: a probe's structured
// capture crosses the out-of-process wire. It now rides #CheckOutput.observed (D-ROLE-5), and
// this test fails if the reply ever drops it.
func TestObservationReplyCarriesTheObservedValue(t *testing.T) {
	out := spec.CheckOutput{ExitStatus: 0, Observed: map[string]any{
		"title": "the display", "width": 1920,
	}}
	reply, err := observationReply(out)
	if err != nil {
		t.Fatalf("observationReply: %v", err)
	}
	var got struct {
		Observed map[string]any `json:"observed"`
	}
	if err := json.Unmarshal(reply.GetResultJson(), &got); err != nil {
		t.Fatalf("decode %s: %v", reply.GetResultJson(), err)
	}
	if got.Observed["title"] != "the display" || got.Observed["width"] != float64(1920) {
		t.Fatalf("observed = %#v, want the captured document", got.Observed)
	}
}
