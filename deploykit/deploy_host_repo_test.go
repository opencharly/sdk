package deploykit

import (
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

func TestTypedNativeRepoHostCell(t *testing.T) {
	cfg := func(tmpl string) *buildkit.DistroConfig {
		return &buildkit.DistroConfig{Distro: map[string]*spec.ResolvedDistro{"fixture": {
			Format: map[string]*spec.Format{"rpm": {Phases: &spec.PhaseSet{Install: &spec.PhaseTemplates{Install: tmpl}}}},
		}}}
	}
	repo := spec.ActionPackageRepo{Name: "fixture", Url: "https://pkg.example.invalid/repo", Gpgkey: "https://pkg.example.invalid/key"}
	tmpl := `{{range .Repos}}{{.name}} {{.url}} {{.gpgkey}} {{.enable_for_native_repo}}{{end}}{{range .Packages}} unexpected:{{.}}{{end}}`
	got, err := RenderHostPackageRepoCommand(cfg(tmpl), "rpm", repo)
	if err != nil || got != "fixture https://pkg.example.invalid/repo https://pkg.example.invalid/key true" {
		t.Fatalf("render: %q, %v", got, err)
	}
	noKey := repo
	noKey.Gpgkey = ""
	got, err = RenderHostPackageRepoCommand(cfg(`{{range .Repos}}{{if .gpgkey}}key{{else}}no key{{end}}{{end}}`), "rpm", noKey)
	if err != nil || got != "no key" {
		t.Fatalf("optional key: %q, %v", got, err)
	}
	for _, bad := range []struct {
		name, tmpl, format string
		repo               spec.ActionPackageRepo
	}{
		{"no cell", "", "rpm", repo}, {"unknown format", tmpl, "deb", repo}, {"empty result", " ", "rpm", repo},
		{"invalid template", "{{", "rpm", repo}, {"no URL", tmpl, "rpm", spec.ActionPackageRepo{Name: "fixture"}},
	} {
		t.Run(bad.name, func(t *testing.T) {
			got, err := RenderHostPackageRepoCommand(cfg(bad.tmpl), bad.format, bad.repo)
			if got != "" || err == nil {
				t.Fatalf("render: %q, %v", got, err)
			}
		})
	}
}
