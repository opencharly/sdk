package loaderkit

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// TestScaffoldProject_PassesTheDocumentGate runs the charly.yml that `charly box new project`
// writes through the document gate a load applies, so a freshly scaffolded project validates
// as written and declares where its boxes are published (D-CANDY-10: with no effective
// image_registry no box is published).
func TestScaffoldProject_PassesTheDocumentGate(t *testing.T) {
	dir := t.TempDir()
	if err := kit.ScaffoldProject(dir); err != nil {
		t.Fatalf("ScaffoldProject: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, spec.UnifiedFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateNodeDocCUE(spec.UnifiedFileName, data); err != nil {
		t.Fatalf("the scaffolded %s fails the document gate: %v", spec.UnifiedFileName, err)
	}
	var doc struct {
		Default struct {
			ImageRegistry string `yaml:"image_registry"`
		} `yaml:"default"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Default.ImageRegistry == "" {
		t.Errorf("the scaffolded %s names no default.image_registry, so its boxes publish nowhere", spec.UnifiedFileName)
	}
}
