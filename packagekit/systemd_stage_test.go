package packagekit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/proc"
)

// TestSystemdStageIsHeldThenRemoved proves the unit files BuildInfo stages for the package live in
// a held charly-systemd-* directory (so another charly's stale-temp sweep cannot remove them while
// the package is being written) and that the release removes the directory.
func TestSystemdStageIsHeldThenRemoved(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	binary, pluginsDir := fixtureInputs(t)
	opts := BuildOptions{Binary: binary, PluginsDir: pluginsDir, Version: "2026.250.0001", Arch: "amd64", Variant: "minimal"}
	info, release, err := BuildInfo(testPackagingWithSystemd(), "deb", opts)
	if err != nil {
		t.Fatalf("BuildInfo: %v", err)
	}
	var stage string
	for _, c := range info.Contents {
		if strings.HasSuffix(c.Destination, ".service") {
			stage = filepath.Dir(c.Source)
			break
		}
	}
	if !strings.HasPrefix(filepath.Base(stage), "charly-systemd-") {
		t.Fatalf("unit sources are not staged in a charly-systemd-* directory: %q", stage)
	}
	if !proc.TempIsHeld(stage) {
		t.Fatalf("%s is not held while the package still needs it", stage)
	}
	release()
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatalf("release left %s behind: %v", stage, err)
	}
}

// TestBuildLeavesNoSystemdStage proves a full Build removes every directory it staged unit files in.
func TestBuildLeavesNoSystemdStage(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	binary, pluginsDir := fixtureInputs(t)
	opts := BuildOptions{
		Binary: binary, PluginsDir: pluginsDir, Version: "2026.250.0001", Arch: "amd64", Variant: "minimal",
		Formats: []string{"deb", "rpm", "archlinux"}, Out: t.TempDir(),
	}
	if _, err := Build(testPackagingWithSystemd(), opts); err != nil {
		t.Fatalf("Build: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "charly-systemd-*")); len(left) != 0 {
		t.Fatalf("Build left %d staged systemd directories in TMPDIR: %v", len(left), left)
	}
}
