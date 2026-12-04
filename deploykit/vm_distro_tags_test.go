package deploykit

import (
	"slices"
	"testing"

	"github.com/opencharly/spec/spec"
)

// A VM's tag chain carries its distro's version and every ancestor it inherits packages from,
// so a CachyOS guest's checks resolve a package_map's `arch` row — the name the deploy
// installed.
func TestVmDistroTags(t *testing.T) {
	distro := map[string]*spec.ResolvedDistro{
		"arch":    {},
		"cachyos": {Inherits: "arch", InheritPackages: true},
		"debian":  {Version: "13"},
		"ubuntu":  {Version: "26.04", Inherits: "debian"},
	}
	for key, want := range map[string][]string{
		"cachyos": {"cachyos", "arch"},
		"debian":  {"debian:13", "debian"},
		"ubuntu":  {"ubuntu:26.04", "ubuntu"}, // inherits without inherit_packages: no debian packages
		"gentoo":  {"gentoo"},
		"":        nil,
	} {
		if got := VmDistroTags(key, distro); !slices.Equal(got, want) {
			t.Errorf("VmDistroTags(%q) = %v, want %v", key, got, want)
		}
	}
}
