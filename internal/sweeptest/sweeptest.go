// Package sweeptest runs a sweep of the store beside a test that writes into the store.
package sweeptest

import (
	"errors"
	"sync"
	"testing"
)

// Start sweeps over and over until stop, which returns how many blobs the sweep took. list names the blobs that no
// entry has, and remove removes one of them, or answers inUse: storekit's own tests use this too, so it cannot import storekit.
func Start[B any](t *testing.T, list func() ([]B, error), remove func(B) error, inUse error) (stop func() int) {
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
				case !errors.Is(err, inUse):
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
