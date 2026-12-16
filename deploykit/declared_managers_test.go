package deploykit

import (
	"testing"

	"github.com/opencharly/sdk/buildkit"

	"github.com/opencharly/spec/spec"
)

// The candy-level base section is the least-specific level: a manager it declares must reach
// the planner's manager list even when no tag in the image's chain names it. This fails if the
// base iteration in declaredManagers is removed (npm is declared only on the base).
func TestDeclaredManagers_IncludesTheBaseSection(t *testing.T) {
	layer := testCandy("probe", spec.CandyModel{
		TagSections: map[string]spec.TagPkgConfig{
			PackageBaseSection: {Managers: map[string]spec.PackageSection{
				"npm": {Packages: []string{"top"}},
			}},
			"rpm": {Managers: map[string]spec.PackageSection{
				"aur": {Packages: []string{"demo"}},
			}},
		},
	}, spec.CandyView{})
	img := &buildkit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "test-img", Pkg: "rpm", Tags: []string{"rpm"}}}
	got := declaredManagers(layer, img)
	if len(got) < 2 {
		t.Fatalf("declaredManagers = %v, want the base and tag managers", got)
	}
	want := map[string]bool{"npm": true, "aur": true}
	for _, m := range got {
		delete(want, m)
	}
	if len(want) != 0 {
		t.Fatalf("declaredManagers = %v, missing %v (the base section's manager must be collected)", got, want)
	}
}

// A candy-level `package_repo:` with no os_override repo of its own reaches the cascade's
// raw["repo"]; this fails if the base block stops surfacing it.
func TestResolveCascadePackages_CandyLevelRepoOnly(t *testing.T) {
	repo := []map[string]any{{"name": "tools", "url": "https://base.invalid/repo"}}
	layer := testCandy("probe", spec.CandyModel{
		TagSections: map[string]spec.TagPkgConfig{
			PackageBaseSection: {Raw: map[string]any{"repo": repo}},
		},
	}, spec.CandyView{})
	_, raw, matched := ResolveCascadePackages(layer, &buildkit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "img", Pkg: "rpm", Tags: []string{"rpm"}}})
	got, ok := raw["repo"].([]map[string]any)
	if !ok || len(got) != 1 || got[0]["url"] != "https://base.invalid/repo" {
		t.Fatalf("raw[repo] = %#v, want the candy-level repo", raw["repo"])
	}
	if !matched {
		t.Fatal("a base section with a repo must mark the cascade matched")
	}
}
