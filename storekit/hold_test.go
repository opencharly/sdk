package storekit

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// holding is set in the process TestTheHoldOfAProcessEndsWithIt starts: the store whose blob it holds.
const holding = "STOREKIT_TEST_HOLDING"

func freeBlobs(t *testing.T, s *Store) []string {
	t.Helper()
	list, err := s.UnreferencedBlobs()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(list))
	for _, b := range list {
		out = append(out, b.Digest)
	}
	return out
}

// TestASweepLeavesWhatSomebodyHolds (D-STORE-7): until the last holder lets go, and it takes the rest at once.
func TestASweepLeavesWhatSomebodyHolds(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	kept, err := s.PutBlob([]byte("a command reads it"))
	if err != nil {
		t.Fatal(err)
	}
	rest, err := s.PutBlob([]byte("nobody reads it"))
	if err != nil {
		t.Fatal(err)
	}
	holders := make([]func() error, 0, 2)
	for range 2 {
		release, err := s.HoldBlob(kept)
		if err != nil {
			t.Fatal(err)
		}
		holders = append(holders, release)
	}
	for _, release := range holders {
		if free := freeBlobs(t, s); len(free) > 1 || len(free) == 1 && free[0] != rest {
			t.Errorf("a sweep may take %v", free)
		}
		if err := s.RemoveBlob(rest); err != nil {
			t.Error(err)
		}
		if err := s.RemoveBlob(kept); !errors.Is(err, ErrInUse) || !s.HasBlob(kept) {
			t.Errorf("removing what is held: %v", err)
		}
		if err := release(); err != nil {
			t.Error(err)
		}
	}
	if free := freeBlobs(t, s); len(free) != 1 || free[0] != kept {
		t.Errorf("a sweep may take %v", free)
	}
	if err := s.RemoveBlob(kept); err != nil || s.HasBlob(kept) {
		t.Errorf("removing what nobody holds: %v", err)
	}
	if _, err := s.HoldBlob(kept); !errors.Is(err, ErrDamaged) {
		t.Errorf("holding what is gone: %v", err)
	}
}

// TestABlobNobodyCanAskAboutStays: a sweep that cannot see whether somebody holds a blob takes nothing, and nobody holds
// a blob in what is no store.
func TestABlobNobodyCanAskAboutStays(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	dgst, err := s.PutBlob([]byte("nobody may read it"))
	if err != nil {
		t.Fatal(err)
	}
	path, err := s.BlobPath(dgst)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if list, err := s.UnreferencedBlobs(); !errors.Is(err, fs.ErrPermission) || list != nil {
		t.Errorf("a sweep may take %v, %v", list, err)
	}
	if err := s.RemoveBlob(dgst); !errors.Is(err, fs.ErrPermission) || !s.HasBlob(dgst) {
		t.Errorf("removing it: %v", err)
	}
	if _, err := OpenStoreDir(path).HoldBlob(dgst); err == nil {
		t.Error("a file is no store, and something in it is held")
	}
}

// TestTheHoldOfAProcessEndsWithIt (D-STORE-7): also when it is killed.
func TestTheHoldOfAProcessEndsWithIt(t *testing.T) {
	if dir := os.Getenv(holding); dir != "" {
		s := OpenStoreDir(dir)
		dgst, err := s.PutBlob([]byte("held by a process"))
		if err != nil {
			t.Fatal(err)
		}
		release, err := s.HoldBlob(dgst)
		if err != nil {
			t.Fatal(err)
		}
		defer runtime.KeepAlive(release) // a file nobody refers to is closed, and its lock ends
		_, _ = os.Stdout.WriteString(dgst + "\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	dir := filepath.Join(t.TempDir(), "store")
	holder := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTheHoldOfAProcessEndsWithIt$")
	holder.Env = append(os.Environ(), holding+"="+dir)
	in, err := holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	line, _, err := bufio.NewReader(out).ReadLine()
	if err != nil {
		t.Fatal(err)
	}
	s, dgst := OpenStoreDir(dir), string(line)
	if err := s.RemoveBlob(dgst); !errors.Is(err, ErrInUse) {
		t.Errorf("removing what the other process holds: %v", err)
	}
	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = holder.Wait()
	if err := s.RemoveBlob(dgst); err != nil || s.HasBlob(dgst) {
		t.Errorf("removing it after the end of the process: %v", err)
	}
}
