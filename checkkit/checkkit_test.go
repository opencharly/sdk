package checkkit

import (
	"testing"

	"github.com/opencharly/sdk/stepkit"
)

func TestSnapshotCheckEnvNilRunner(t *testing.T) {
	env := SnapshotCheckEnv(nil)
	if env.Mode != "live" {
		t.Fatalf("mode = %q, want live", env.Mode)
	}
}

// TestSnapshotCheckEnvCarriesCandyDirs is the regression guard for candy-relative file
// anchoring on the plugin→host wire leg: SnapshotCheckEnv MUST carry the runner's CandyDirs,
// or the host sees an empty map and a step that names a file relative to its authoring candy
// fails with `candy "…" is absent from the source scan (0 candies scanned)`.
func TestSnapshotCheckEnvCarriesCandyDirs(t *testing.T) {
	dirs := map[string]string{"github.com/opencharly/layer-example": "/cache/layer-example"}
	kr := stepkit.NewRunner(stepkit.RunnerConfig{CandyDirs: dirs})

	ce := SnapshotCheckEnv(kr)
	if len(ce.CandyDirs) != len(dirs) {
		t.Fatalf("SnapshotCheckEnv CandyDirs = %v, want %v", ce.CandyDirs, dirs)
	}
	if ce.CandyDirs["github.com/opencharly/layer-example"] != dirs["github.com/opencharly/layer-example"] {
		t.Errorf("SnapshotCheckEnv dropped/mangled CandyDirs: got %v, want %v", ce.CandyDirs, dirs)
	}
}
