package loaderkit

// scan_candy_need_test.go — the scan-time half of the need projection (D-CAP-6, D-HW-1): a
// candy's authored `need:` must land on CandyView.Need, the surface the resolved envelope and
// the image's ai.opencharly.need label read. Without it the field is inert
// (opencharly/sdk#789).

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
	"gopkg.in/yaml.v3"
)

func TestScanInlineCandy_Need(t *testing.T) {
	ly := &spec.CandyYAML{}
	if err := yaml.Unmarshal([]byte("name: gpu-candy\nneed:\n  gpu: {}\n  device:\n    kvm: {}\n"), ly); err != nil {
		t.Fatalf("decode an authored candy: %v", err)
	}

	_, v, _ := ScanInlineCandy("gpu-candy", t.TempDir(), ly)

	if v.Need.Gpu == nil {
		t.Error("CandyView.Need.Gpu = nil for an authored `gpu: {}`, want a non-nil empty map (any vendor, D-HW-9)")
	}
	if _, ok := v.Need.Device["kvm"]; !ok {
		t.Errorf("CandyView.Need.Device = %v, want the authored kvm entry (the missing projection leaves it empty)", v.Need.Device)
	}
}

func TestScanCandyManifest_Need(t *testing.T) {
	dir := t.TempDir()
	manifest := "name: need-candy\nneed:\n  gpu:\n    nvidia:\n      memory: 8G\n"
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write the candy manifest: %v", err)
	}
	parse := func(path string) (*spec.CandyYAML, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var ly spec.CandyYAML
		if err := yaml.Unmarshal(data, &ly); err != nil {
			return nil, err
		}
		return &ly, nil
	}

	_, v, _, err := ScanCandyManifest(dir, "need-candy", spec.UnifiedFileName, parse)
	if err != nil {
		t.Fatalf("scan the candy manifest: %v", err)
	}

	if got := v.Need.Gpu["nvidia"].Memory; got != "8G" {
		t.Errorf("CandyView.Need.Gpu[nvidia].Memory = %q, want 8G (the missing projection leaves it empty)", got)
	}
}
