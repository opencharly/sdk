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
	sum := sha256.Sum256([]byte(key))
	return lock.AcquireFileLockWithin(filepath.Join(root, "store", hex.EncodeToString(sum[:])+".lock"), true, wait)
}
