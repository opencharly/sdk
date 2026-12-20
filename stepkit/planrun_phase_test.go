package stepkit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// §16.5: a box walk runs the artifact checks and a live walk the others; other steps run in both.
func TestObserves(t *testing.T) {
	artifact := spec.Step{Check: "c", Verb: "file"}
	deployment := spec.Step{Check: "c", Verb: "http"}
	run := spec.Step{Run: "r", Command: "true"}
	for _, c := range []struct {
		mode spec.CheckRunMode
		step spec.Step
		want bool
	}{
		{spec.CheckModeBox, artifact, true},
		{spec.CheckModeBox, deployment, false},
		{spec.CheckModeLive, artifact, false},
		{spec.CheckModeLive, deployment, true},
		{spec.CheckModeBox, run, true},
		{spec.CheckModeLive, run, true},
	} {
		if got := observes(c.mode, &c.step); got != c.want {
			t.Errorf("observes(%v, %+v) = %v, want %v", c.mode, c.step, got, c.want)
		}
	}
}
