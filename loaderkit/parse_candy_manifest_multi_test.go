package loaderkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// A candy manifest provides one candy: a manifest declaring several is refused, naming every
// declared candy, instead of returning the first and silently dropping the rest.
func TestParseCandyManifest_RefusesSeveralCandies(t *testing.T) {
	twoCandies := `libvirt-group:
    description: The libvirt daemon group
    package:
        - dnsmasq
virtualization:
    description: The QEMU and libvirt stack
    package:
        - qemu
`
	cases := []struct {
		name string
		body string
	}{
		{"node form", twoCandies},
		// A top-level scalar makes ParseDoc fail, so the manifest takes the flat-scan route.
		{"flat-scan fallback", "version: 2026.232.0520\n" + twoCandies},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "charly.yml")
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			c, _, err := ParseCandyManifest(path, spec.Threaded{Kinds: map[string]bool{"candy": true}}, spec.CandyVocab{})
			if err == nil {
				t.Fatalf("ParseCandyManifest returned candy %q with no error; want the multi-candy manifest refused", c.Name)
			}
			for _, want := range []string{"libvirt-group", "virtualization", "candy/<name>/"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to contain %q", err, want)
				}
			}
			if c != nil {
				t.Errorf("returned candy %q beside the error, want nil", c.Name)
			}
		})
	}
}
