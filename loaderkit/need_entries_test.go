package loaderkit

import (
	"testing"

	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

// entriesOf reads the entries one capability type has in a need.
func entriesOf(t *testing.T, need spec.Need, word string) map[string]map[string]any {
	t.Helper()
	entries, err := rawbody.Entries[map[string]any](need, word)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}
