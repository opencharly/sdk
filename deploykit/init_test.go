package deploykit

import (
	"github.com/opencharly/sdk/rawbody"
	"os"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestGenerateInitFragments covers GenerateInitFragments'
// fragment-assembly naming, which lives in this package as real production
// code (candy/plugin-deploy-pod's
// overlay build reaches it directly). RenderService is stubbed with a minimal
// fragment renderer so the test isolates GenerateInitFragments' own orchestration
// (candy ordering, per-candy fragment files) from
// candy/plugin-init's template engine, which charly's own service_render_test.go
// already covers in depth.

func fakeRenderService(name string, entry *spec.Service, def *spec.ResolvedInit, ctx spec.ServiceRenderContext) (*spec.RenderedService, error) {
	// Mirror the REAL render path: renderService applies BuildServiceRenderContext
	// before touching a template. Without this the double diverged from production
	// — it read entry-derived fields the caller happened to pre-seed, so it kept
	// passing while the caller's projection was dead code, and it would have kept
	// passing had that projection been wrong rather than merely redundant.
	ctx = spec.BuildServiceRenderContext(name, entry, ctx)
	return &spec.RenderedService{UnitText: "[program:" + ctx.Name + "]\ncommand=" + ctx.Exec + "\n"}, nil
}

func TestGenerateInitFragments(t *testing.T) {
	tmpDir := t.TempDir()

	// Schema-driven: each candy's service: list contains structured entries.
	// GenerateInitFragments iterates them and calls RenderService per entry.
	g := &Generator{
		BuildDir: tmpDir,
		Candies: map[string]CandyModel{
			"python": NewSpecCandyModel(spec.CandyModel{Name: "python"}, spec.CandyView{}),
			"svc": NewSpecCandyModel(spec.CandyModel{
				Name:    "svc",
				Service: rawbody.Encode(map[string]spec.Service{"svc": {Exec: "svc serve"}}, "service"),
			}, spec.CandyView{}),
			"other": NewSpecCandyModel(spec.CandyModel{
				Name:    "other",
				Service: rawbody.Encode(map[string]spec.Service{"other": {Exec: "other run"}}, "service"),
			}, spec.CandyView{}),
		},
		RenderService: fakeRenderService,
	}

	supervisordDef := &spec.ResolvedInit{
		Model:       "fragment_assembly",
		FragmentDir: "supervisor",
		ServiceSchema: &spec.InitServiceSchema{
			SupportsPackaged: false,
			ServiceTemplate:  "[program:{{.Name}}]\ncommand={{.Exec}}\n",
		},
	}

	err := g.GenerateInitFragments("test-image", "supervisord", supervisordDef, []string{"python", "svc", "other"})
	if err != nil {
		t.Fatalf("GenerateInitFragments() error = %v", err)
	}

	// Candy ordering: python=1, svc=2, other=3. Each candy with service entries
	// gets ONE fragment file named <NN>-<candy>.conf containing all its entries.
	data, err := os.ReadFile(tmpDir + "/test-image/supervisor/02-svc.conf")
	if err != nil {
		t.Fatalf("reading svc supervisor fragment: %v", err)
	}
	if !strings.Contains(string(data), "[program:svc]") {
		t.Errorf("svc fragment missing [program:svc]; got: %q", string(data))
	}
	if !strings.Contains(string(data), "command=svc serve") {
		t.Errorf("svc fragment missing exec command; got: %q", string(data))
	}

	data, err = os.ReadFile(tmpDir + "/test-image/supervisor/03-other.conf")
	if err != nil {
		t.Fatalf("reading other supervisor fragment: %v", err)
	}
	if !strings.Contains(string(data), "[program:other]") {
		t.Errorf("other fragment missing [program:other]; got: %q", string(data))
	}

	// python has no service: entry → no fragment file.
	if _, err := os.Stat(tmpDir + "/test-image/supervisor/01-python.conf"); err == nil {
		t.Error("python should not produce a fragment")
	}
}
