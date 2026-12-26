package storekit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockLayout is the lock of the index. Who changes the index or sweeps a blob takes it, on the directory of the layout
// itself. Different runtime roots or symlink paths to the same directory still lock the same inode. Readers do not take
// this lock, and the layout needs no sidecar. Closing the descriptor releases the lock, including on process exit.
func (s *Store) lockLayout(ctx context.Context) (func() error, error) {
	return lockDir(ctx, s.dir, syscall.LOCK_EX)
}

// Writing keeps a sweep away while the caller stores content and then the entry that has it: until the entry is
// there, a sweep finds the content in nobody's use. Any number of writers go on at once. A sweep waits
// for them, and answers with ErrBusy when one takes long.
//
// The lock is on the directory of the blobs, so it holds between processes with different runtime roots, and the
// layout needs no lock file.
func (s *Store) Writing() (release func() error, err error) {
	blobs := filepath.Join(s.dir, blobDir)
	if err := s.makeDirs(blobs); err != nil {
		return nil, err
	}
	return lockDir(context.Background(), blobs, syscall.LOCK_SH)
}

// ErrBusy is the error of a wait for a lock on a directory, of the store or of its views, that took too long. Who
// has the lock is alive, because the locks of a process end with it.
var ErrBusy = errors.New("another process has the lock for too long")

// sweeping waits until nobody stores content, and keeps writers away.
func (s *Store) sweeping() (func() error, error) {
	return lockDir(context.Background(), filepath.Join(s.dir, blobDir), syscall.LOCK_EX)
}

func lockDir(ctx context.Context, dir string, how int) (func() error, error) {
	return lockDirWithin(ctx, dir, how, layoutLockWait)
}

func lockDirWithin(ctx context.Context, dir string, how int, wait time.Duration) (func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	ce := func(err error) (func() error, error) { _ = f.Close(); return nil, err }
	window, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	timer := time.NewTicker(5 * time.Millisecond)
	defer timer.Stop()
	for {
		err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			return f.Close, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return ce(fmt.Errorf("lock %s: %w", dir, err))
		}
		select {
		case <-window.Done():
			if err := ctx.Err(); err != nil {
				return ce(err)
			}
			return ce(fmt.Errorf("lock %s: %w", dir, ErrBusy))
		case <-timer.C:
		}
	}
}
