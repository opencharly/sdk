package loaderkit

import "testing"

// The path of a derived view names the versions of the schema and of the loader, so a change of either makes another
// view.
func TestReshapeViewIdentityFollowsTheSchemaAndTheLoader(t *testing.T) {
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
		id := reshapeViewIdentity()
		if len(id) != viewIdentityLen {
			t.Fatalf("identity %q has %d characters, want %d", id, len(id), viewIdentityLen)
		}
		if other, ok := seen[id]; ok {
			t.Fatalf("a newer %q and a newer %q have the one identity %q", newer, other, id)
		}
		seen[id] = newer
	}
}
