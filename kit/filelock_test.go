package kit

import (
	"errors"
	"io/fs"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// A non-blocking acquire of an already-held lock must report ErrLockBusy, and
// the lock must be re-acquirable once released — the duplicate-run guard.
func TestAcquireFileLock_NonBlockingBusyThenReusable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")

	rel1, err := AcquireFileLock(path, false)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	if _, err := AcquireFileLock(path, false); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("second acquire while held: want ErrLockBusy, got %v", err)
	}
	if err := rel1(); err != nil {
		t.Fatalf("release: %v", err)
	}
	rel2, err := AcquireFileLock(path, false)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	if err := rel2(); err != nil {
		t.Fatalf("release after re-acquire: %v", err)
	}
}

// A blocking acquire must WAIT for the current holder to release rather than
// failing — and it must not proceed before the release. Deterministic without a
// sleep: the child blocks in flock and can only proceed after rel1() runs, by
// which point `released` is already set.
func TestAcquireFileLock_BlockingWaitsForRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "y.lock")

	rel1, err := AcquireFileLock(path, true)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	var released atomic.Bool
	got := make(chan error, 1)
	go func() {
		rel2, err := AcquireFileLock(path, true) // blocks until rel1() runs
		if err != nil {
			got <- err
			return
		}
		defer func() { _ = rel2() }()
		if !released.Load() {
			got <- errors.New("blocking acquire returned before the holder released")
			return
		}
		got <- nil
	}()

	released.Store(true)
	if err := rel1(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}

// The build lock of a package directory is keyed by that directory: while it is held, nobody else gets it, and the
// lock of another directory is free.
func TestAcquireLocalPkgBuildLock_IsKeyedByTheDirectory(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("CHARLY_CACHE_HOME", cache)
	locks := func() (found []string) {
		if err := filepath.WalkDir(cache, func(at string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				found = append(found, at)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return found
	}
	above := t.TempDir()
	first, err := AcquireLocalPkgBuildLock(filepath.Join(above, "one"))
	if err != nil {
		t.Fatal(err)
	}
	held := locks()
	if len(held) != 1 {
		t.Fatalf("the lock files are %v, want one", held)
	}
	if _, err := AcquireFileLock(held[0], false); !errors.Is(err, ErrLockBusy) {
		t.Errorf("a second taker gets %v, want ErrLockBusy", err)
	}
	other, err := AcquireLocalPkgBuildLock(filepath.Join(above, "two"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(first(), other()); err != nil {
		t.Fatal(err)
	}
	again, err := AcquireLocalPkgBuildLock(filepath.Join(above, "one"))
	if err != nil {
		t.Fatal(err)
	}
	if found := locks(); len(found) != 2 {
		t.Errorf("the lock files are %v, want one for each directory", found)
	}
	if err := again(); err != nil {
		t.Fatal(err)
	}
}
