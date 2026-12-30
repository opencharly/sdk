package deploykit

// content_wiring_test.go — per-image resolvers at each deploykit consumer. Every consumer below
// wires ResolveContent (or ResolveEnvConfig) into its output; a nil image (the shape the other
// tests pass) resolves the base alone and cannot tell that wiring from a direct layer.* read. Each test
// here feeds a MATCHING non-nil image and a non-matching one over the same candy, whose per-tag
// content lives only in the `os_override:` section, so reverting any consumer to layer.* fails.

import (
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

const (
	wiringBaseFile = "/etc/base.conf"
	wiringArchFile = "/etc/arch.conf"
)

// wiringImage returns an image whose distro tag chain selects (arch) or does not select (fedora)
// the candy's `arch` os_override section.
func wiringImage(name string, distros ...string) *buildkit.ResolvedBox {
	img := installBox("pac", "RUN pacman -S --noconfirm --needed {{range .Packages}}{{.}} {{end}}\n")
	img.Name = name
	img.Distro = distros
	return img
}

func TestEmitScratchStages_OSOverrideFilePerImage(t *testing.T) {
	root := t.TempDir()
	g := &Generator{
		Dir: root,
		Candies: map[string]CandyModel{
			"base-and-tag": NewSpecCandyModel(spec.CandyModel{
				Name:      "base-and-tag",
				SourceDir: root,
				File:      map[string]spec.File{wiringBaseFile: {Copy: "etc/base.conf"}},
				TagSections: map[string]spec.TagPkgConfig{
					"arch": {File: map[string]spec.File{wiringArchFile: {Copy: "etc/arch.conf"}}},
				},
			}, spec.CandyView{Name: "base-and-tag"}),
			// Its only file lives under the arch os_override, so its stage existence follows the
			// resolved content too.
			"tag-only": NewSpecCandyModel(spec.CandyModel{
				Name:      "tag-only",
				SourceDir: root,
				TagSections: map[string]spec.TagPkgConfig{
					"arch": {File: map[string]spec.File{"/etc/only.conf": {Copy: "etc/only.conf"}}},
				},
			}, spec.CandyView{Name: "tag-only"}),
		},
	}

	var arch strings.Builder
	g.EmitScratchStages(&arch, wiringImage("arch-box", "arch"), []string{"base-and-tag", "tag-only"})
	for _, want := range []string{
		"FROM scratch AS base-and-tag\nCOPY etc/arch.conf etc/arch.conf\nCOPY etc/base.conf etc/base.conf\n",
		"FROM scratch AS tag-only\nCOPY etc/only.conf etc/only.conf\n",
	} {
		if !strings.Contains(arch.String(), want) {
			t.Errorf("arch scratch stages missing %q:\n%s", want, arch.String())
		}
	}

	var fedora strings.Builder
	g.EmitScratchStages(&fedora, wiringImage("fedora-box", "fedora"), []string{"base-and-tag", "tag-only"})
	if !strings.Contains(fedora.String(), "FROM scratch AS base-and-tag\nCOPY etc/base.conf etc/base.conf\n") {
		t.Errorf("fedora scratch stages missing the base source:\n%s", fedora.String())
	}
	for _, reject := range []string{"etc/arch.conf", "FROM scratch AS tag-only", "etc/only.conf"} {
		if strings.Contains(fedora.String(), reject) {
			t.Errorf("fedora scratch stages carry %q, want the non-matching os_override content absent:\n%s", reject, fedora.String())
		}
	}
}
