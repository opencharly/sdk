package loaderkit

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// scaffolded writes the project the three `charly box new` commands make: the root document, one candy
// and one box that requires it.
func scaffolded(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := kit.ScaffoldProject(dir); err != nil {
		t.Fatalf("ScaffoldProject: %v", err)
	}
	if err := kit.ScaffoldCandy(dir, "my-candy"); err != nil {
		t.Fatalf("ScaffoldCandy: %v", err)
	}
	if err := kit.AddBox(dir, "my-box", "arch-image", []string{"my-candy"}); err != nil {
		t.Fatalf("AddBox: %v", err)
	}
	return dir
}

// document reads one document of the project through the gate a load applies.
func document(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateNodeDocCUE(filepath.Base(filepath.Dir(path)), data); err != nil {
		t.Errorf("%s fails the document gate: %v", path, err)
	}
	if err := yaml.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// TestScaffoldProject_IsAProject: the root document names its repository, which makes the directory a
// project (DESIGN, *Parse rules*), lists the directories its nodes are discovered in as paths (`#TextSet`), and
// says where boxes are published (D-CANDY-10).
func TestScaffoldProject_IsAProject(t *testing.T) {
	dir := scaffolded(t)
	var root struct {
		Repo     string   `yaml:"repo"`
		Discover []string `yaml:"discover"`
		Default  struct {
			ImageRegistry string `yaml:"image_registry"`
		} `yaml:"default"`
	}
	document(t, filepath.Join(dir, spec.UnifiedFileName), &root)
	if root.Repo == "" {
		t.Error("the root document has no repo:, so its directory is no project")
	}
	if want := []string{kit.DefaultBoxDir, kit.DefaultCandyDir}; !slices.Equal(root.Discover, want) {
		t.Errorf("discover: = %q, want %q", root.Discover, want)
	}
	if root.Default.ImageRegistry == "" {
		t.Error("the root document names no default.image_registry, so its boxes publish nowhere")
	}
}

// TestScaffoldProject_CandyAndBoxHaveOneForm: a new candy and a new box are nodes without a kind word,
// with DESIGN's fields and no other, and the candy has content of its own (D-VAL-8).
func TestScaffoldProject_CandyAndBoxHaveOneForm(t *testing.T) {
	dir := scaffolded(t)
	for _, tc := range []struct {
		sub, name string
		want      []string
	}{
		{kit.DefaultCandyDir, "my-candy", []string{"description", "package", "step"}},
		{kit.DefaultBoxDir, "my-box", []string{"description", "from", "require"}},
	} {
		var doc map[string]map[string]any
		document(t, filepath.Join(dir, tc.sub, tc.name, spec.UnifiedFileName), &doc)
		if len(doc) != 1 {
			t.Errorf("%s: %d nodes, want one", tc.name, len(doc))
		}
		var got []string
		for field := range doc[tc.name] {
			got = append(got, field)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s has the fields %q, want %q", tc.name, got, tc.want)
		}
	}
}
