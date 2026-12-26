package storekit

import (
	"os"
	"strings"
	"testing"
	"time"
)

// One process at a time has the lock of a key, and that of another key is free. No lock file is in the store.
func TestOneHasTheLockOfAKey(t *testing.T) {
	s := newTestStore(t)
	t.Setenv("CHARLY_RUNTIME_DIR", t.TempDir())
	long := "plugin/" + strings.Repeat("a", 300)
	release, err := LockKey(long, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := LockKey(long, 50*time.Millisecond); err == nil {
		_ = again()
		t.Fatal("two have the lock of one key")
	}
	other, err := LockKey(long+"b", 50*time.Millisecond)
	if err != nil {
		t.Fatalf("the lock of another key: %v", err)
	}
	if err := other(); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	again, err := LockKey(long, time.Second)
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	if err := again(); err != nil {
		t.Fatal(err)
	}
	if in, err := os.ReadDir(s.Dir()); err != nil || len(in) != 0 {
		t.Fatalf("the locks left %v in the store, %v", in, err)
	}
}
