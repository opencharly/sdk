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

// lockLayout serializes cooperating StoreKit writers by the OCI layout itself.
// Different runtime roots or symlink paths to the same directory still lock the
// same inode. Readers remain lock-free and the layout needs no sidecar.
// Closing the descriptor releases the lock, including on process exit.
func (s *Store) lockLayout(ctx context.Context) (func() error, error) {
	return lockDir(ctx, s.dir, syscall.LOCK_EX)
}

// Writing keeps a sweep away while the caller stores content and then the entry that has it: until the entry is
// there, a sweep finds the content in nobody's use. Any number of writers go on at once, and a sweep waits for them.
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

// sweeping waits until nobody stores content, and keeps writers away.
func (s *Store) sweeping() (func() error, error) {
	return lockDir(context.Background(), filepath.Join(s.dir, blobDir), syscall.LOCK_EX)
}

func lockDir(ctx context.Context, dir string, how int) (func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	ce := func(err error) (func() error, error) { _ = f.Close(); return nil, err }
	window, cancel := context.WithTimeout(ctx, indexLockWait)
	defer cancel()
	timer := time.NewTicker(5 * time.Millisecond)
	defer timer.Stop()
	for {
		if err := window.Err(); err != nil {
			return ce(err)
		}
		err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			if err := window.Err(); err != nil {
				return ce(err)
			}
			return f.Close, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return ce(fmt.Errorf("lock OCI layout: %w", err))
		}
		select {
		case <-window.Done():
			return ce(window.Err())
		case <-timer.C:
		}
	}
}
