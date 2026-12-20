package loaderkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// generatedSystemList is the system plugin list the charly release build writes
// (scripts/gen-system-config.py of opencharly/charly: a generated header comment, a top-level
// `plugin:` map keyed by word, each entry `{repo: opencharly/plugin-<word>, release: vYYYY.DDD.HHMM}`
// with the time of day written with four digits), the compiled-in plugins first, each at the tag of
// its own module, then the pinned `box`.
const generatedSystemList = "testdata/charly-system.yml"

// TestSystemPluginsReadsTheGeneratedList pins the seam between the generator and the reader: the
// reader accepts exactly the file the release build renders, header comment and flow-form rows
// included, and each entry keeps the release the generator wrote.
func TestSystemPluginsReadsTheGeneratedList(t *testing.T) {
	path, err := filepath.Abs(generatedSystemList)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(SystemConfigEnv, path)
	roots, err := SystemPlugins()
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 12 {
		t.Fatalf("the generated list has 12 entries, the reader returned %d: %v", len(roots), roots)
	}
	for word, ref := range roots {
		if want := "opencharly/plugin-" + word; string(ref.Repo) != want {
			t.Errorf("%s: repo = %q, want %q", word, ref.Repo, want)
		}
	}
	// A release cut before 10:00 keeps its leading zero: the repository tag pairs `v2026.351.0103`
	// with the module version `v0.2026351.103`, and the entry names the tag.
	if got := string(roots["harness-kind"].Release); got != "v2026.351.0103" {
		t.Errorf("harness-kind release = %q, want v2026.351.0103", got)
	}
	if got := string(roots["box"].Release); got != "v2026.353.0953" {
		t.Errorf("box release = %q, want v2026.353.0953", got)
	}
}

// TestSystemPluginsRefusesATimeOfDayWithoutItsLeadingZero is the other half of the seam: a release
// written the way a module version is (three digits, `v2026.351.103`) is not a repository tag, and
// the reader refuses it naming the file, so a generator that stops padding fails here and not in a
// candidate.
func TestSystemPluginsRefusesATimeOfDayWithoutItsLeadingZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charly-system.yml")
	if err := os.WriteFile(path, []byte("plugin:\n    harness-kind: {repo: opencharly/plugin-harness-kind, release: v2026.351.103}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SystemConfigEnv, path)
	_, err := SystemPlugins()
	if err == nil || !strings.Contains(err.Error(), "release") || !strings.Contains(err.Error(), path) {
		t.Fatalf("a three-digit time of day must be refused naming the release and %s, got: %v", path, err)
	}
}
