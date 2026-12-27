package storekit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLayoutLockChild(t *testing.T) {
	if os.Getenv("STOREKIT_TEST_LOCK_CHILD") != "yes" {
		return
	}
	s, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	release, err := s.store.lockLayout(ctx)
	if err == nil {
		_ = release()
		t.Fatal("child unexpectedly acquired parent's lock")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected real lock contention: %v", err)
	}
}

func TestLayoutLockCrossRuntime(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	t.Setenv("CHARLY_RUNTIME_DIR", t.TempDir())
	s, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	blob, err := s.store.PutBlob([]byte("disposable layout writer control"))
	if err != nil {
		t.Fatal(err)
	}
	release, err := s.store.lockLayout(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	held := true
	defer func() {
		if held {
			_ = release()
		}
	}()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := []string{}
	for _, line := range os.Environ() {
		if !strings.HasPrefix(line, "CHARLY_RUNTIME_DIR=") {
			env = append(env, line)
		}
	}
	other := t.TempDir()
	cmd := exec.Command(binary, "-test.run=^TestLayoutLockChild$")
	env = append(env, "CHARLY_RUNTIME_DIR="+other, "STOREKIT_TEST_LOCK_CHILD=yes")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child did not observe contention: %v %s", err, out)
	}
	if err = release(); err != nil {
		t.Fatal(err)
	}
	held = false
	t.Setenv("CHARLY_RUNTIME_DIR", other)
	if err = s.store.RemoveBlob(blob); err != nil {
		t.Fatal(err)
	}
	if s.store.HasBlob(blob) {
		t.Fatal("cleanup failed after release")
	}
	entries, err := os.ReadDir(s.store.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != blobDir {
		t.Fatalf("layout changed by locking: %v", entries)
	}
	t.Log("different runtime roots; independent process observed contention; cleanup succeeds after release; no sidecar")
}
