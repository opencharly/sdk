package buildcache

import (
	"fmt"

	"github.com/opencharly/sdk/storekit"
)

// linkView makes viewPath a hard link to a program of the store. It is never a copy: a link that cannot be made is
// an error, so nothing is on the disk twice without anyone knowing. A program that is running keeps the file it
// was started from.
func linkView(store *storekit.Store, payloadDigest, viewPath string) error {
	if err := store.LinkBlob(payloadDigest, viewPath); err != nil {
		return fmt.Errorf("link payload %s: %w", payloadDigest, err)
	}
	return nil
}

// SharedView reports whether viewPath and the store's payload blob are the SAME file (the same
// inode), i.e. that the bytes exist once. Callers and tests ASSERT the sharing with this rather
// than assume it — the operator's "cached once" property is proven by measuring the inode, never
// by the absence of an error.
func SharedView(store *storekit.Store, payloadDigest, viewPath string) (bool, error) {
	blobPath, err := store.BlobPath(payloadDigest)
	if err != nil {
		return false, fmt.Errorf("resolve blob path for %s: %w", payloadDigest, err)
	}
	return storekit.SameFile(viewPath, blobPath)
}
