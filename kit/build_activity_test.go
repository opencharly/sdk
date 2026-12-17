package kit

import (
	"os"
	"path/filepath"
	"testing"
)

// TestBuildActivityDir_HonoursTheCacheRootOverride pins the D-STORE-1 / TODO 7.2 boundary
// for this path: the cache root is relocated by its own overrides (`CHARLY_CACHE_HOME`, or
// the compatibility `CHARLY_CACHE_DIR`), so every caller-built cache path must land under
// the one that is set. A hand-built `$XDG_CACHE_HOME/charly` passes the no-override case
// and silently fails this one.
func TestBuildActivityDir_HonoursTheCacheRootOverride(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_HOME", "")
	t.Setenv("CHARLY_CACHE_DIR", root)

	dir, err := BuildActivityDir()
	if err != nil {
		t.Fatalf("BuildActivityDir: %v", err)
	}
	want := filepath.Join(root, "locks", "builds")
	if dir != want {
		t.Fatalf("BuildActivityDir() = %q, want %q (CHARLY_CACHE_DIR is the one cache root)", dir, want)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("BuildActivityDir did not create %q: %v", dir, err)
	}
}

// TestBuildActivityDir_NoOverrideIsTheUserCacheRoot keeps the no-override shape pinned,
// so the change above cannot relocate the default install.
func TestBuildActivityDir_NoOverrideIsTheUserCacheRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("CHARLY_CACHE_HOME", "")
	t.Setenv("CHARLY_CACHE_DIR", "")
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Skipf("no user cache dir: %v", err)
	}

	dir, err := BuildActivityDir()
	if err != nil {
		t.Fatalf("BuildActivityDir: %v", err)
	}
	if want := filepath.Join(cache, "charly", "locks", "builds"); dir != want {
		t.Fatalf("BuildActivityDir() = %q, want %q", dir, want)
	}
}
