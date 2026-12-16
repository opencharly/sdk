package loaderkit

import (
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// TestScanInlineCandy_Distro pins that a candy's authored `os_override:` sections reach its view
// as sorted distro tags: a consumer compiling for a venue that names this candy as its image
// reads them instead of the operator host's distro (opencharly/plugin-build#106).
func TestScanInlineCandy_Distro(t *testing.T) {
	ly := &spec.CandyYAML{}
	doc := "name: probe-pkg\nos_override:\n  ubuntu:\n    package:\n      - cowsay\n  debian:\n    package:\n      - cowsay\n"
	if err := yaml.Unmarshal([]byte(doc), ly); err != nil {
		t.Fatalf("decode an authored candy: %v", err)
	}

	_, v, _ := ScanInlineCandy("probe-pkg", t.TempDir(), ly)

	want := []string{"debian", "ubuntu"}
	if !reflect.DeepEqual(v.Distro, want) {
		t.Fatalf("CandyView.Distro = %v, want %v", v.Distro, want)
	}
}
