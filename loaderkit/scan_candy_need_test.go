package loaderkit

// scan_candy_need_test.go — the scan-time half of the need projection (D-CAP-6, D-HW-1): a
// candy's authored `need:` lands on CandyView.Need, the surface the resolved envelope and the
// image's ai.opencharly.need label read.

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/internal/needtest"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

func TestScanInlineCandy_Need(t *testing.T) {
	ly := &spec.CandyYAML{}
	if err := yaml.Unmarshal([]byte("name: gpu-candy\nneed:\n  gpu: {}\n  device:\n    kvm: {}\n"), ly); err != nil {
		t.Fatalf("decode an authored candy: %v", err)
	}

	_, v, _, err := ScanInlineCandy("gpu-candy", t.TempDir(), ly)
	if err != nil {
		t.Fatal(err)
	}

	if needtest.Entries(t, v.Need, "gpu") == nil {
		t.Error("CandyView.Need: gpu = nil for an authored `gpu: {}`, want a non-nil empty map (any vendor, D-HW-9)")
	}
	if _, ok := needtest.Entries(t, v.Need, "device")["kvm"]; !ok {
		t.Errorf("CandyView.Need: device = %v, want the authored kvm entry (the missing projection leaves it empty)", needtest.Entries(t, v.Need, "device"))
	}
}

func TestScanCandyManifest_Need(t *testing.T) {
	dir := t.TempDir()
	manifest := "name: need-candy\nneed:\n  gpu:\n    nvidia:\n      memory: 8G\n"
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write the candy manifest: %v", err)
	}
	parse := func(path string) (*spec.CandyYAML, []spec.WordUse, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		var ly spec.CandyYAML
		if err := yaml.Unmarshal(data, &ly); err != nil {
			return nil, nil, err
		}
		return &ly, nil, nil
	}

	_, v, _, err := ScanCandyManifest(dir, "need-candy", spec.UnifiedFileName, parse)
	if err != nil {
		t.Fatalf("scan the candy manifest: %v", err)
	}

	if got := needtest.Entries(t, v.Need, "gpu")["nvidia"]["memory"]; got != "8G" {
		t.Errorf("CandyView.Need: gpu.nvidia.memory = %q, want 8G (the missing projection leaves it empty)", got)
	}
}

// An endpoint that does not decode is an error naming the candy, on both scan paths.
func TestScanCandy_EndpointThatDoesNotDecode(t *testing.T) {
	ly := &spec.CandyYAML{}
	if err := yaml.Unmarshal([]byte("name: web\nprovide:\n  endpoint:\n    http: {port: none}\n"), ly); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, _, inline := ScanInlineCandy("web", dir, ly)
	_, _, _, manifest := ScanCandyManifest(dir, "web", spec.UnifiedFileName, func(string) (*spec.CandyYAML, []spec.WordUse, error) { return ly, nil, nil })
	for path, err := range map[string]error{"inline": inline, "manifest": manifest} {
		if err == nil || !strings.HasPrefix(err.Error(), `candy "web": provide: endpoint: `) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// An endpoint that writes no transport has the schema's default, so it equals one that writes it:
// two endpoints are compared by their whole address (D-VAL-15).
func TestScanCandy_EndpointHasTheDefaultTransport(t *testing.T) {
	ly := &spec.CandyYAML{}
	if err := yaml.Unmarshal([]byte("name: web\nprovide:\n  endpoint:\n    web: {port: 8080}\n    dns: {port: 53, transport: udp}\n"), ly); err != nil {
		t.Fatal(err)
	}
	m, v, _, err := ScanInlineCandy("web", t.TempDir(), ly)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]spec.Endpoint{"web": {Port: 8080, Transport: "tcp"}, "dns": {Port: 53, Transport: "udp"}}
	if !maps.Equal(m.Endpoint, want) || !maps.Equal(v.Endpoints, want) {
		t.Errorf("model = %v, view = %v, want %v", m.Endpoint, v.Endpoints, want)
	}
}
