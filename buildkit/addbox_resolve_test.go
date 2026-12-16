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
// file kit.AddBox produces, decoded as the loader reads a box body, starts from its source and
// takes its build format from the os that source names.
func TestResolveBox_ResolvesABoxAddBoxWrote(t *testing.T) {
	dir := t.TempDir()
	if err := kit.AddBox(dir, "my-box", "fedora-image", []string{"my-candy"}); err != nil {
		t.Fatalf("AddBox: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, kit.DefaultBoxDir, "my-box", spec.UnifiedFileName))
	if err != nil {
		t.Fatal(err)
	}
	var node map[string]spec.BoxConfig
	if err := yaml.Unmarshal(data, &node); err != nil {
		t.Fatalf("decode the box AddBox wrote: %v", err)
	}
	cfg := &spec.Config{
		Default:     &spec.DocumentDefault{ImageRegistry: "ghcr.io/example"},
		Box:         boxMapOf(map[string]spec.BoxConfig{"my-box": node["my-box"]}),
		PluginKinds: fedoraKinds(),
	}
	resolved, err := ResolveBox(cfg, "my-box", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox refuses the box AddBox wrote: %v", err)
	}
	if resolved.Pkg != "rpm" {
		t.Errorf("Pkg = %q, want rpm", resolved.Pkg)
	}
}
