package deploykit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// A render step compiles: the walk applies it through the host's renderer, so compilation
// no longer refuses it.
func TestCompileRunSteps_RenderCompiles(t *testing.T) {
	layer := testCandy("probe", spec.CandyModel{Step: []spec.Step{
		{Run: "configure", Render: &spec.Render{
			Skeleton: "/etc/a.tmpl",
			RenderFields: spec.RenderFields{
				Config: map[string]any{},
				Out:    "/etc/a.conf",
			},
		}},
	}}, spec.CandyView{})
	steps, err := CompileRunSteps(layer, testResolvedBox(), HostContext{})
	if err != nil {
		t.Fatalf("CompileRunSteps: %v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("got %d steps, want 1", len(steps))
	}
}

// A background run step is compiled like any other: the venue walk starts it detached.
func TestCompileRunSteps_BackgroundCompiles(t *testing.T) {
	layer := testCandy("probe", spec.CandyModel{Step: []spec.Step{
		{Run: "serve", Command: "sleep 100", Background: true},
	}}, spec.CandyView{})
	steps, err := CompileRunSteps(layer, testResolvedBox(), HostContext{})
	if err != nil {
		t.Fatalf("CompileRunSteps: %v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("got %d steps, want 1", len(steps))
	}
}
