// Package sweeptest runs a sweep of the store beside a test that writes into the store.
package sweeptest

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

// Start sweeps over and over until stop, which returns how many blobs the sweep took. list names the blobs that no
// entry has, and remove removes one of them. An error of later says that a round after this one may take the blob:
// another process needs it, or stores all the time. storekit's own tests use this too, so it cannot import storekit.
func Start[B any](t *testing.T, list func() ([]B, error), remove func(B) error, later ...error) (stop func() int) {
	t.Helper()
	end := make(chan struct{})
	taken := 0
	var sweeper sync.WaitGroup
	sweeper.Go(func() {
		for last := false; !last; {
			select {
			case <-end:
				last = true // one round more, for what became free since the round before
			default:
			}
			free, err := list()
			if err != nil {
				t.Error(err)
				return
			}
			for _, blob := range free {
				switch err := remove(blob); {
				case err == nil:
					taken++
				case !slices.ContainsFunc(later, func(l error) bool { return errors.Is(err, l) }):
					t.Error(err)
				}
			}
		}
	})
	return func() int {
		close(end)
		sweeper.Wait()
		return taken
	}
}
