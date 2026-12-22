package deploykit

import (
	"context"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// A candy's files are written by destination path before its run: steps, and a step switches
// user only when its own differs (D-IR-4).
func TestEmitContent_FilesThenRunSteps(t *testing.T) {
	content := "hello"
	layer := testCandy("probe", spec.CandyModel{
		File: map[string]spec.File{
			"/opt/b": {Link: "/opt/a"},
			"/opt/a": {Content: &content, Mode: "0600"},
		},
		RunOps: []spec.Step{{Run: "install", Command: "make install", RunAs: "root"}},
	}, spec.CandyView{})
	var b strings.Builder
	g := &Generator{Dir: t.TempDir()}
	user, err := g.emitContent(&b, layer, testResolvedBox(), t.TempDir(), ".build/probe")
	if err != nil {
		t.Fatalf("emitContent: %v", err)
	}
	out := b.String()
	written, linked, ran := strings.Index(out, "--chmod=0600"), strings.Index(out, "ln -s"), strings.Index(out, "make install")
	if written < 0 || linked < written || ran < linked {
		t.Fatalf("want /opt/a, then the /opt/b link, then the run step:\n%s", out)
	}
	if user != "0" && strings.Count(out, "USER ") != 1 {
		t.Errorf("user = %q after:\n%s", user, out)
	}
}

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

// A generator with a host renderer emits the document it produced to the step's out: path.
func TestEmitContent_RenderWritesThroughTheSeam(t *testing.T) {
	layer := testCandy("probe", spec.CandyModel{RunOps: []spec.Step{
		{Run: "configure", Render: &spec.Render{
			Schema: "#Release",
			RenderFields: spec.RenderFields{
				Config: map[string]any{"version": "v2026.311.0226"},
				Out:    "/etc/a.yaml",
			},
		}},
	}}, spec.CandyView{})
	var b strings.Builder
	g := &Generator{Dir: t.TempDir(), Render: fakeRenderSeam{body: "version: v2026.311.0226\n"}}
	if _, err := g.emitContent(&b, layer, testResolvedBox(), t.TempDir(), ".build/probe"); err != nil {
		t.Fatalf("emitContent: %v", err)
	}
	out := b.String()
	if !strings.Contains(out, "cat > /etc/a.yaml") || !strings.Contains(out, "version: v2026.311.0226") {
		t.Fatalf("the generator did not emit the rendered document:\n%s", out)
	}
}

// fakeRenderSeam is a host renderer returning a fixed document.
type fakeRenderSeam struct{ body string }

func (f fakeRenderSeam) RenderStep(context.Context, *spec.Step) ([]byte, error) {
	return []byte(f.body), nil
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

// A file: copy entry pulls its source from the candy's own build stage, with the default mode.
func TestEmitContent_FileCopyPullsFromTheCandyStage(t *testing.T) {
	layer := testCandy("probe", spec.CandyModel{
		File: map[string]spec.File{
			"/etc/m.j2": {Copy: "/etc/m"},
		},
	}, spec.CandyView{})
	var b strings.Builder
	g := &Generator{Dir: t.TempDir()}
	if _, err := g.emitContent(&b, layer, testResolvedBox(), t.TempDir(), ".build/probe"); err != nil {
		t.Fatalf("emitContent: %v", err)
	}
	want := "COPY --from=probe --chmod=0644 /etc/m /etc/m.j2\n"
	if out := b.String(); !strings.Contains(out, want) {
		t.Fatalf("want %q in:\n%s", want, out)
	}
}
