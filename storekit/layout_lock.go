package storekit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// lockLayout serializes cooperating StoreKit writers by the OCI layout itself.
// Different runtime roots or symlink paths to the same directory still lock the
// same inode. Readers remain lock-free and the layout needs no sidecar.
// Closing the descriptor releases the lock, including on process exit.
func (s *Store) lockLayout(ctx context.Context) (func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(s.dir)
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
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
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
