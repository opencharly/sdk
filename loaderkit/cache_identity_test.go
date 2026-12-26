package loaderkit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// The key of a merged tree has the versions of the schema and of the loader, so a change of either merges again.
func TestMergedTreeKeyFollowsTheSchemaAndTheLoader(t *testing.T) {
	orig := moduleIdentityFn
	t.Cleanup(func() { moduleIdentityFn = orig })
	seen := map[string]string{}
	for _, newer := range []string{"", specModulePath, sdkModulePath} {
		moduleIdentityFn = func(path string) string {
			if path == newer {
				return path + "@v2"
			}
			return path + "@v1"
		}
		key, err := mergedTreeKey(&spec.LoadedProject{})
		if err != nil {
			t.Fatal(err)
		}
		if other, ok := seen[key]; ok {
			t.Fatalf("a newer %q and a newer %q have the one key %q", newer, other, key)
		}
		seen[key] = newer
	}
}
