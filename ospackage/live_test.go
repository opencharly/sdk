package ospackage

import (
	"slices"
	"testing"

	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
)

// TestThisHostSaysWhatItLacks asks the package manager of the host it runs on: a package every system of the family has,
// something a package provides under another name, and one that nobody has. A plugin has no environment (D-PROTO-2).
func TestThisHostSaysWhatItLacks(t *testing.T) {
	t.Setenv("PATH", "")
	host, err := hostenv.DetectHostDistro()
	if err != nil {
		t.Skip(err)
	}
	here := map[string][]spec.OsPackage{"pac": {"bash", "sh"}, "deb": {"dpkg", "awk"}, "rpm": {"rpm", "system-release"}}[host.FormatHint()]
	if here == nil {
		t.Skipf("no package manager of %s is known", host.ID)
	}
	asked := slices.Insert(slices.Clone(here), 1, "charly-none", "charly-nobody")
	missing, err := Missing(t.Context(), asked)
	if want := []spec.OsPackage{"charly-none", "charly-nobody"}; err != nil || !slices.Equal(missing, want) {
		t.Errorf("of %v this host lacks %v, %v; want %v", asked, missing, err, want)
	}
	if missing, err := Missing(t.Context(), here); err != nil || len(missing) != 0 {
		t.Errorf("of %v this host lacks %v, %v", here, missing, err)
	}
}
