package deploykit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkitdrive"
)

// TestIsolateDaemonRootsConfinesTheDaemonToTempDirs is the control for the second half
// of opencharly/sdk#778: a `go test ./...` in this package must never start, adopt or
// reclaim the host's SHARED per-user BuildKit daemon, because that daemon belongs to
// whichever process started it (on the CI fleet, whichever job). isolateDaemonRoots must
// move both the cache root (StateRoot) and the runtime root (SocketPath) under the
// test's own temp dirs, and clear every CHARLY_* root override, which names a COMPLETE
// charly root and would otherwise defeat the XDG values.
func TestIsolateDaemonRootsConfinesTheDaemonToTempDirs(t *testing.T) {
	hostCache, hostRuntime := os.Getenv("XDG_CACHE_HOME"), os.Getenv("XDG_RUNTIME_DIR")
	isolateDaemonRoots(t)

	cache := os.Getenv("XDG_CACHE_HOME")
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	// A no-op isolation hands the host's own values straight back; the roots must MOVE,
	// and they must be absolute.
	if cache == hostCache || runtime == hostRuntime {
		t.Fatalf("isolateDaemonRoots did not move the roots off the host values (cache=%q runtime=%q)", cache, runtime)
	}
	if !filepath.IsAbs(cache) || !filepath.IsAbs(runtime) {
		t.Fatalf("the isolation must set absolute XDG roots, got cache=%q runtime=%q", cache, runtime)
	}
	for _, key := range []string{"CHARLY_CACHE_HOME", "CHARLY_CACHE_DIR", "CHARLY_STATE_HOME", "CHARLY_RUNTIME_DIR"} {
		if v := os.Getenv(key); v != "" {
			t.Errorf("%s=%q survived the isolation; a complete-root override defeats the XDG values", key, v)
		}
	}

	stateRoot, err := buildkitdrive.StateRoot()
	if err != nil {
		t.Fatalf("StateRoot: %v", err)
	}
	if !strings.HasPrefix(stateRoot, cache+string(filepath.Separator)) {
		t.Errorf("StateRoot() = %q, want it under the isolated XDG_CACHE_HOME %q", stateRoot, cache)
	}

	socket, err := buildkitdrive.SocketPath()
	if err != nil {
		t.Fatalf("SocketPath: %v", err)
	}
	if !strings.HasPrefix(socket, runtime+string(filepath.Separator)) {
		t.Errorf("SocketPath() = %q, want it under the isolated XDG_RUNTIME_DIR %q", socket, runtime)
	}
}
