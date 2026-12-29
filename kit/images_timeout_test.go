package kit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRemoveImagesByReferenceEndsAnEngineThatHangs: a container engine that never answers does not hold the caller. The
// call ends it at engineCommandTimeout, so the engine never comes to its last line, however loaded the machine is.
func TestRemoveImagesByReferenceEndsAnEngineThatHangs(t *testing.T) {
	old := engineCommandTimeout
	engineCommandTimeout = 200 * time.Millisecond
	t.Cleanup(func() { engineCommandTimeout = old })

	engine, ended := filepath.Join(t.TempDir(), "engine"), filepath.Join(t.TempDir(), "ended")
	if err := os.WriteFile(engine, []byte("#!/bin/sh\nsleep 60\n: >'"+ended+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	RemoveImagesByReference(engine, "test-overlay")
	if _, err := os.Stat(ended); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the engine ran to its end: %v", err)
	}
}
