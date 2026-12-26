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
