package deploykit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

func tagServiceCandy() CandyModel {
	return NewSpecCandyModel(spec.CandyModel{
		Name:    "svc",
		Service: rawbody.Encode(map[string]spec.Service{"base-svc": {Exec: "base run"}}, "service"),
		TagSections: map[string]spec.TagPkgConfig{
			"arch": {Service: map[string]spec.Service{"arch-svc": {Exec: "arch run"}}},
		},
	}, spec.CandyView{Name: "svc"})
}

// TestGenerateInitFragments_OSOverrideServicePerImage proves the init fragment compile resolves
// the candy's services for the image's tag chain: an `os_override.arch.service` renders into the
// arch image's fragment and is absent from a fedora image's fragment, while the base service is
// in both.
func TestGenerateInitFragments_OSOverrideServicePerImage(t *testing.T) {
	def := &spec.ResolvedInit{
		Model:       "fragment_assembly",
		FragmentDir: "supervisor",
		ServiceSchema: &spec.InitServiceSchema{
			ServiceTemplate: "[program:{{.Name}}]\ncommand={{.Exec}}\n",
		},
	}
	g := &Generator{
		BuildDir: t.TempDir(),
		Candies:  map[string]CandyModel{"svc": tagServiceCandy()},
		Boxes: map[string]*ResolvedBox{
			"arch-box":   {ResolvedBox: spec.ResolvedBox{Distro: []string{"arch"}, Home: "/home/user"}},
			"fedora-box": {ResolvedBox: spec.ResolvedBox{Distro: []string{"fedora"}, Home: "/home/user"}},
		},
		RenderService: fakeRenderService,
	}
	for box, tc := range map[string]struct{ want, reject string }{
		"arch-box":   {want: "command=arch run", reject: ""},
		"fedora-box": {want: "command=base run", reject: "command=arch run"},
	} {
		want, reject := tc.want, tc.reject
		if err := g.GenerateInitFragments(box, "supervisord", def, []string{"svc"}); err != nil {
			t.Fatalf("GenerateInitFragments(%s): %v", box, err)
		}
		data, err := os.ReadFile(filepath.Join(g.BuildDir, box, "supervisor", "01-svc.conf"))
		if err != nil {
			t.Fatalf("reading %s fragment: %v", box, err)
		}
		body := string(data)
		if !strings.Contains(body, want) {
			t.Errorf("%s fragment missing %q:\n%s", box, want, body)
		}
		if reject != "" && strings.Contains(body, reject) {
			t.Errorf("%s fragment carries %q, want the non-matching os_override service absent:\n%s", box, reject, body)
		}
		if !strings.Contains(body, "command=base run") {
			t.Errorf("%s fragment missing the base service fallback:\n%s", box, body)
		}
	}
}

// TestEmitInitAssembly_OSOverridePackagedServicePerImage proves a packaged service under an
// `os_override:` tag section is enabled only on the image whose tag chain selects it.
func TestEmitInitAssembly_OSOverridePackagedServicePerImage(t *testing.T) {
	def := &spec.ResolvedInit{
		SystemEnableTemplate: "RUN systemctl enable{{range .Units}} {{.}}{{end}}\n",
	}
	g := &Generator{Candies: map[string]CandyModel{
		"svc": NewSpecCandyModel(spec.CandyModel{
			Name:    "svc",
			Service: rawbody.Encode(map[string]spec.Service{"base.socket": {Scope: "system"}}, "service"),
			TagSections: map[string]spec.TagPkgConfig{
				"arch": {Service: map[string]spec.Service{"arch.socket": {Scope: "system"}}},
			},
		}, spec.CandyView{Name: "svc"}),
	}}
	active := map[string]*spec.ResolvedInit{"systemd": def}
	for box, tc := range map[string]struct{ distro, want, reject string }{
		"arch-box":   {"arch", "arch.socket", ""},
		"fedora-box": {"fedora", "base.socket", "arch.socket"},
	} {
		img := &ResolvedBox{ResolvedBox: spec.ResolvedBox{Distro: []string{tc.distro}}, InitSystem: "systemd"}
		want, reject := tc.want, tc.reject
		var b strings.Builder
		if err := g.EmitInitAssembly(&b, img, []string{"svc"}, active, map[string]bool{}); err != nil {
			t.Fatalf("EmitInitAssembly(%s): %v", box, err)
		}
		got := b.String()
		if !strings.Contains(got, want) {
			t.Errorf("%s assembly missing %q:\n%s", box, want, got)
		}
		if reject != "" && strings.Contains(got, reject) {
			t.Errorf("%s assembly carries %q, want the non-matching tagged unit absent:\n%s", box, reject, got)
		}
	}
}
