// Package needtest reads the open need of a test's result.
package needtest

import (
	"testing"

	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

// Entries returns the entries a need writes for one capability type, by name.
func Entries(t testing.TB, need spec.Need, word string) map[string]map[string]any {
	t.Helper()
	entries, err := rawbody.Entries[map[string]any](need, word)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}
