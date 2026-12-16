package buildkit

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// TestResolveBox_ResolvesABoxAddBoxWrote resolves the box `charly box new box` writes: the box
// file kit.AddBox produces, decoded as the loader reads a box body, must carry the build formats
// ResolveBox requires for an external base.
func TestResolveBox_ResolvesABoxAddBoxWrote(t *testing.T) {
	dir := t.TempDir()
	if err := kit.AddBox(dir, "my-box", "quay.io/fedora/fedora:43", []string{"rpm"}, []string{"my-candy"}); err != nil {
		t.Fatalf("AddBox: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, kit.DefaultBoxDir, "my-box", spec.UnifiedFileName))
	if err != nil {
		t.Fatal(err)
	}
	var node map[string]struct {
		Candy spec.BoxConfig `yaml:"candy"`
	}
	if err := yaml.Unmarshal(data, &node); err != nil {
		t.Fatalf("decode the box AddBox wrote: %v", err)
	}
	cfg := &spec.Config{
		Default: &spec.DocumentDefault{ImageRegistry: "ghcr.io/example"},
		Box:     boxMapOf(map[string]spec.BoxConfig{"my-box": node["my-box"].Candy}),
	}
	resolved, err := ResolveBox(cfg, "my-box", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox refuses the box AddBox wrote: %v", err)
	}
	if resolved.Pkg != "rpm" {
		t.Errorf("Pkg = %q, want rpm", resolved.Pkg)
	}
}
