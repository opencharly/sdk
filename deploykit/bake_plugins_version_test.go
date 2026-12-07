package deploykit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestEmitBakedPluginsStampsTheRefVersion proves the bake path threads the ref's version into the
// compiled plugin: the staged binary reports the @-ref's version, and a regression that dropped
// ref.Version() from the build request would leave it empty.
func TestEmitBakedPluginsStampsTheRefVersion(t *testing.T) {
	srcDir, err := filepath.Abs(filepath.Join("..", "buildcache", "testdata", "versionprobe"))
	if err != nil {
		t.Fatal(err)
	}

	consumer := NewSpecCandyModel(
		spec.CandyModel{BakePlugin: []string{"@example.com/plugin-stub:v0.9.9"}},
		spec.CandyView{Name: "consumer"},
	)
	plugin := NewSpecCandyModel(
		spec.CandyModel{SourceDir: srcDir},
		spec.CandyView{
			Name: "plugin-stub", IsPlugin: true,
			PluginProviders: []string{"verb:stub"},
		},
	)

	buildDir := t.TempDir()
	var b strings.Builder
	if err := EmitBakedPlugins(
		context.Background(), &b, buildDir, "box",
		[]string{"consumer"},
		map[string]CandyModel{"consumer": consumer, "example.com/plugin-stub": plugin},
	); err != nil {
		t.Fatalf("EmitBakedPlugins: %v", err)
	}

	staged := filepath.Join(buildDir, "box", ".plugins", "plugin-stub")
	if err := os.Chmod(staged, 0o755); err != nil {
		t.Fatalf("make the staged plugin executable: %v", err)
	}
	out, err := exec.Command(staged).Output()
	if err != nil {
		t.Fatalf("run the baked plugin: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "v0.9.9" {
		t.Fatalf("baked plugin reports %q, want the ref's version v0.9.9", got)
	}
}
