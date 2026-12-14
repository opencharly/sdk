package deploykit

import (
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

// A run step an install cannot apply fails, rather than running as something else.
func TestCompileRunSteps_RefusesWhatItCannotApply(t *testing.T) {
	for _, step := range []spec.Step{
		{Run: "serve", Command: "sleep 100", Background: true},
		{Run: "configure", Render: &spec.Render{Skeleton: "/etc/a.tmpl"}},
	} {
		layer := testCandy("probe", spec.CandyModel{Step: []spec.Step{step}}, spec.CandyView{})
		if _, err := CompileRunSteps(layer, testResolvedBox()); err == nil {
			t.Errorf("%q compiled, want a refusal", step.Run)
		}
	}
}
