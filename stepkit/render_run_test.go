package stepkit

import (
	"context"
	"strings"
	"testing"

	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// A `render:` run step is written from the host's RenderSeam : the
// host resolves the schema or fills the skeleton, the walk writes the bytes to out:.
func TestRunOne_RenderStepWritesTheHostsDocument(t *testing.T) {
	pc := &renderPlanContext{fakePlanContext: &fakePlanContext{env: map[string]string{}}}
	pc.seam = func(s *spec.Step) ([]byte, error) {
		if s.Render == nil || s.Render.Schema != "#Release" {
			t.Fatalf("seam saw %#v, want the step's schema render", s.Render)
		}
		return []byte("version: v2026.311.0226\n"), nil
	}
	step := &spec.Step{Run: "manifest", Render: &spec.Render{
		Schema: "#Release",
		RenderFields: spec.RenderFields{
			Config: map[string]any{"version": "v2026.311.0226"},
			Out:    "/tmp/release.yaml",
		},
	}}
	if r := RunOne(context.Background(), pc, step); r.Status != spec.StatusPass {
		t.Fatalf("render step → %v %q, want spec.StatusPass", r.Status, r.Message)
	}
	script := pc.lastScript
	if !strings.Contains(script, "cat > /tmp/release.yaml") {
		t.Fatalf("the walk did not write out: to the out path:\n%s", script)
	}
	if !strings.Contains(script, "version: v2026.311.0226") {
		t.Fatalf("the walk did not write the rendered bytes:\n%s", script)
	}
	// With run_as it is written as that account, the way a command runs.
	want := &asVenue{}
	if _, _, _, err := specexec.RunCaptureAs(t.Context(), want, script, "postgres"); err != nil {
		t.Fatal(err)
	}
	step.RunAs = "postgres"
	if r := RunOne(t.Context(), pc, step); r.Status != spec.StatusPass || pc.lastScript != want.scripts[0] {
		t.Errorf("as postgres: %v %q ran\n%s\nwant\n%s", r.Status, r.Message, pc.lastScript, want.scripts[0])
	}
}

// A plan context with no RenderSeam refuses the step loudly, never running it as something else.
func TestRunOne_RenderStepWithoutSeamFailsLoudly(t *testing.T) {
	pc := &fakePlanContext{env: map[string]string{}}
	step := &spec.Step{Run: "manifest", Render: &spec.Render{
		Skeleton: "/etc/a.tmpl",
		RenderFields: spec.RenderFields{
			Config: map[string]any{},
			Out:    "/tmp/a.yaml",
		},
	}}
	r := RunOne(context.Background(), pc, step)
	if r.Status != spec.StatusFail {
		t.Fatalf("render step without a seam → %v %q, want spec.StatusFail", r.Status, r.Message)
	}
	if !strings.Contains(r.Message, "render") {
		t.Errorf("message = %q, want it to name the render step", r.Message)
	}
}

// renderPlanContext carries a RenderSeam and records the script the walk ran.
type renderPlanContext struct {
	*fakePlanContext
	seam       func(*spec.Step) ([]byte, error)
	lastScript string
}

func (p *renderPlanContext) Exec() spec.CheckExecutor { return captureExecutor{pc: p} }

func (p *renderPlanContext) RenderStep(_ context.Context, s *spec.Step) ([]byte, error) {
	return p.seam(s)
}

// captureExecutor records the script the walk ran and reports success.
type captureExecutor struct{ pc *renderPlanContext }

func (c captureExecutor) RunCapture(_ context.Context, script string) (string, string, int, error) {
	c.pc.lastScript = script
	return "", "", 0, nil
}

func (captureExecutor) Kind() string { return "container" }
