package storekit

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"time"

	"github.com/opencharly/spec/lock"
)

// LockKey lets one process at a time make the content of a key, so that the others find it made. The caller looks
// the key up again once it has the lock. Past wait it answers with an error that names the holder.
//
// The lock file is below the runtime root, because a store holds nothing but its layout. Processes with different
// runtime roots do not wait for each other: both do the work, and the store takes the content of both. The file's name
// is a digest, as a key can be longer than a file name.
func LockKey(key string, wait time.Duration) (release func() error, err error) {
	root, err := Dir(RootRuntime)
	if err != nil {
		return nil, err
	}
	return lockKeyIn(filepath.Join(root, "store"), key, wait)
}

// LockKey is LockKey for the content of this store, below the runtime root the store was opened with.
func (s *Store) LockKey(key string, wait time.Duration) (release func() error, err error) {
	if s.runtime == "" {
		return LockKey(key, wait)
	}
	return lockKeyIn(filepath.Join(s.runtime, "store"), key, wait)
}

func lockKeyIn(dir, key string, wait time.Duration) (func() error, error) {
	sum := sha256.Sum256([]byte(key))
	return lock.AcquireFileLockWithin(filepath.Join(dir, hex.EncodeToString(sum[:])+".lock"), true, wait)
}
