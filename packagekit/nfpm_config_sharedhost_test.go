package packagekit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goreleaser/nfpm/v2/files"
)

func writeBin(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestBuildContentsSharedHost verifies the shared-host packaging layout
// (opencharly/sdk#256): the `charly-lib` host ships once, each plugin is a
// symlink to it, and the providers manifest rides along.
func TestBuildContentsSharedHost(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "charly")
	writeBin(t, binary)
	pluginsDir := filepath.Join(dir, "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeBin(t, filepath.Join(pluginsDir, "charly-lib"))
	if err := os.Symlink("charly-lib", filepath.Join(pluginsDir, "plugin-clean")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginsDir, "plugin-clean.providers"), []byte("command:clean\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writePluginCandy(t, pluginsDir, "plugin-clean", "")

	contents, err := buildContents(binary, pluginsDir, []string{"clean"})
	if err != nil {
		t.Fatalf("buildContents: %v", err)
	}
	byDest := map[string]*files.Content{}
	for _, c := range contents {
		byDest[c.Destination] = c
	}
	if c := byDest["/usr/lib/charly/plugins/charly-lib"]; c == nil || c.Type == files.TypeSymlink {
		t.Errorf("shared host staged wrong (want a real file): %+v", c)
	}
	if c := byDest["/usr/lib/charly/plugins/plugin-clean"]; c == nil {
		t.Error("plugin symlink not staged")
	} else if c.Type != files.TypeSymlink || c.Source != "charly-lib" {
		t.Errorf("plugin must ship as a symlink to charly-lib: type=%q source=%q", c.Type, c.Source)
	}
	if byDest["/usr/lib/charly/plugins/plugin-clean.providers"] == nil {
		t.Error("providers manifest not staged")
	}
}

// TestBuildContentsRejectsPlainPlugin — the per-plugin binary layout is retired;
// a regular-file plugin entry is a hard error, never silently shipped.
func TestBuildContentsRejectsPlainPlugin(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "charly")
	writeBin(t, binary)
	pluginsDir := filepath.Join(dir, "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeBin(t, filepath.Join(pluginsDir, "charly-lib"))
	writeBin(t, filepath.Join(pluginsDir, "plugin-doctor")) // a real binary, not a symlink

	_, err := buildContents(binary, pluginsDir, []string{"doctor"})
	if err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("buildContents(plain plugin) = %v, want a regular-file error", err)
	}
}

// TestBuildContentsRequiresHost — a plugin symlink with no host is a dangling
// link; fail loudly.
func TestBuildContentsRequiresHost(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "charly")
	writeBin(t, binary)
	pluginsDir := filepath.Join(dir, "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("charly-lib", filepath.Join(pluginsDir, "plugin-clean")); err != nil {
		t.Fatal(err)
	}
	_, err := buildContents(binary, pluginsDir, []string{"clean"})
	if err == nil || !strings.Contains(err.Error(), "shared host") {
		t.Fatalf("buildContents(no host) = %v, want a shared-host error", err)
	}
}

// TestBuildContentsDerivesThePluginFileName — a variant entry is the plugin's WORD (D-PLUG-4):
// packagekit derives `plugin-<word>` and refuses a word whose file is absent, naming the file.
func TestBuildContentsDerivesThePluginFileName(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "charly")
	writeBin(t, binary)
	pluginsDir := filepath.Join(dir, "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeBin(t, filepath.Join(pluginsDir, "charly-lib"))
	if err := os.Symlink("charly-lib", filepath.Join(pluginsDir, "plugin-doctor")); err != nil {
		t.Fatal(err)
	}
	contents, err := buildContents(binary, pluginsDir, []string{"doctor"})
	if err != nil {
		t.Fatalf("buildContents(word): %v", err)
	}
	found := false
	for _, c := range contents {
		if c.Destination == "/usr/lib/charly/plugins/plugin-doctor" {
			found = true
		}
		if c.Destination == "/usr/lib/charly/plugins/doctor" {
			t.Errorf("the word was shipped as a file name: %s", c.Destination)
		}
	}
	if !found {
		t.Error("plugin-doctor was not staged from the word `doctor`")
	}
	if _, err := buildContents(binary, pluginsDir, []string{"nurse"}); err == nil || !strings.Contains(err.Error(), "plugin-nurse") {
		t.Fatalf("a missing word's file must be refused naming plugin-nurse: %v", err)
	}
}
