package kit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// system_info_test.go — the `system:` section populator for the per-host
// charly.yml. The populator must (1) write the host identity into the `system:`
// section and (2) preserve every other key (the deployments, provides:, section:, ledger:).

func TestWriteSystemInfoPreservesOtherKeys(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "charly.yml")
	// Pre-existing per-host config with a deployment and a plugin's section.
	existing := "version: 2026.240.1943\nweb-local:\n    pod:\n        image: web\nsection:\n    build:\n        concurrency: 2\n"
	if err := os.WriteFile(cfg, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	info := spec.SystemInfo{
		Hostname:      "testhost",
		DistroID:      "fedora",
		DistroVersion: "43",
		Kernel:        "6.8.0",
		Arch:          "amd64",
		UpdatedAt:     "2026-08-29T10:00:00Z",
	}
	if err := writeSystemInfo(cfg, info); err != nil {
		t.Fatalf("writeSystemInfo: %v", err)
	}

	data, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version  string `yaml:"version"`
		WebLocal *struct {
			Pod *struct {
				Image string `yaml:"image"`
			} `yaml:"pod"`
		} `yaml:"web-local"`
		Section map[string]map[string]int `yaml:"section"`
		System  *struct {
			Hostname string `yaml:"hostname"`
			DistroID string `yaml:"distro_id"`
		} `yaml:"system"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("not valid YAML: %v", err)
	}
	if doc.Version != "2026.240.1943" {
		t.Fatalf("version lost: %q", doc.Version)
	}
	if doc.WebLocal == nil || doc.WebLocal.Pod == nil || doc.WebLocal.Pod.Image != "web" {
		t.Fatal("deploy node lost or corrupted")
	}
	if doc.Section["build"]["concurrency"] != 2 {
		t.Fatal("the section of a plugin is lost")
	}
	if doc.System == nil || doc.System.Hostname != "testhost" || doc.System.DistroID != "fedora" {
		t.Fatalf("system section wrong: %+v", doc.System)
	}
}
