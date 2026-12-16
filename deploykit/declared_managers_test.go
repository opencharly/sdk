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
