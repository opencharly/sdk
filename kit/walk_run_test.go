package kit

import (
	"context"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// renderWalkSeam is a host renderer for the install walk.
type renderWalkSeam struct{ body string }

func (r renderWalkSeam) RenderStep(context.Context, *spec.Step) ([]byte, error) {
	return []byte(r.body), nil
}

// A render step in an install plan writes the host renderer's document to its out: path.
func TestWalkPlans_RenderStepWritesTheDocument(t *testing.T) {
	exec := newFakeExec()
	plan := spec.InstallPlanView{Steps: []spec.InstallStepView{
		{Kind: "Run", Scope: spec.ScopeSystem, CandyName: "c", Step: &spec.Step{
			Run: "configure",
			Render: &spec.Render{
				Skeleton: "/etc/a.tmpl",
				RenderFields: spec.RenderFields{
					Config: map[string]any{},
					Out:    "/etc/a.conf",
				},
			},
		}},
	}}
	if _, err := WalkPlans(context.Background(), exec, []spec.InstallPlanView{plan}, WalkOpts{Render: renderWalkSeam{body: "hello\n"}}); err != nil {
		t.Fatalf("WalkPlans: %v", err)
	}
	if got := string(exec.puts["/etc/a.conf"]); got != "hello\n" {
		t.Fatalf("out: = %q, want the renderer's document", got)
	}
}

// Without a host renderer the walk refuses the step loudly, naming the issue.
func TestWalkPlans_RenderStepWithoutRendererFailsLoudly(t *testing.T) {
	exec := newFakeExec()
	plan := spec.InstallPlanView{Steps: []spec.InstallStepView{
		{Kind: "Run", Scope: spec.ScopeSystem, CandyName: "c", Step: &spec.Step{
			Run: "configure",
			Render: &spec.Render{
				Skeleton: "/etc/a.tmpl",
				RenderFields: spec.RenderFields{
					Config: map[string]any{},
					Out:    "/etc/a.conf",
				},
			},
		}},
	}}
	_, err := WalkPlans(context.Background(), exec, []spec.InstallPlanView{plan}, WalkOpts{})
	if err == nil || !strings.Contains(err.Error(), "no renderer") {
		t.Fatalf("WalkPlans = %v, want a loud no-renderer refusal", err)
	}
}
