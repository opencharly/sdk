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
	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

const (
	wiringBaseFile = "/etc/base.conf"
	wiringArchFile = "/etc/arch.conf"
)

// wiringCandy declares base #Content at the candy level and an `arch` os_override section adding
// a file, var, service, mount and path_append only on an image whose tag chain carries `arch`.
func wiringCandy() spec.CandyReader {
	return testCandy("wiring", spec.CandyModel{
		File: map[string]spec.File{
			wiringBaseFile: {Copy: "etc/base.conf"},
		},
		Vars: map[string]string{"MODE": "base"},
		Env: &spec.EnvConfig{
			Vars:       map[string]string{"BASE_ENV": "1"},
			PathAppend: []string{"/opt/base/bin"},
		},
		Service: rawbody.Encode(map[string]spec.Service{
			"base-svc": {Exec: "/usr/bin/base-svc", Scope: "system"},
		}, "service"),
		TagSections: map[string]spec.TagPkgConfig{
			"arch": {
				File: map[string]spec.File{
					wiringArchFile: {Copy: "etc/arch.conf"},
				},
				Vars:       map[string]string{"MODE": "arch", "ARCH_ONLY": "yes"},
				PathAppend: []string{"/opt/arch/bin"},
				Service: map[string]spec.Service{
					"arch-svc": {Exec: "/usr/bin/arch-svc", Scope: "system"},
				},
				Mount: map[string]spec.MountPoint{
					"arch-data": {Path: "/data/arch"},
				},
			},
		},
	}, spec.CandyView{
		Name:        "wiring",
		Description: "wiring fixture",
		InitSystems: map[string]bool{"supervisord": true},
		Volumes:     rawbody.Encode(map[string]spec.MountPoint{"base-data": {Path: "/data/base"}}, "mounts"),
	})
}

// wiringImage returns an image whose distro tag chain selects (arch) or does not select (fedora)
// the candy's `arch` os_override section.
func wiringImage(name string, distros ...string) *buildkit.ResolvedBox {
	img := installBox("pac", "RUN pacman -S --noconfirm --needed {{range .Packages}}{{.}} {{end}}\n")
	img.Name = name
	img.Distro = distros
	return img
}

func TestCollectDescriptions_OSOverrideVarsPerImage(t *testing.T) {
	cfg := boxCfg(map[string][]string{"box": {"wiring"}})
	layers := map[string]spec.CandyReader{"wiring": wiringCandy()}

	matching := CollectDescriptions(cfg, layers, "box", wiringImage("arch-box", "arch"))
	if matching == nil || len(matching.Candy) != 1 {
		t.Fatalf("matching CollectDescriptions = %+v, want one candy description", matching)
	}
	vars := matching.Candy[0].Vars
	if vars["MODE"] != "arch" || vars["ARCH_ONLY"] != "yes" {
		t.Errorf("matching image description vars = %v, want the arch os_override MODE=arch and ARCH_ONLY=yes", vars)
	}

	other := CollectDescriptions(cfg, layers, "box", wiringImage("fedora-box", "fedora"))
	if other == nil || len(other.Candy) != 1 {
		t.Fatalf("non-matching CollectDescriptions = %+v, want one candy description", other)
	}
	vars = other.Candy[0].Vars
	if vars["MODE"] != "base" {
		t.Errorf("non-matching image description MODE = %q, want base", vars["MODE"])
	}
	if _, ok := vars["ARCH_ONLY"]; ok {
		t.Errorf("non-matching image description carries ARCH_ONLY: %v", vars)
	}
}

func TestWriteCandySteps_OSOverrideContentPerImage(t *testing.T) {
	// Every file and var lives only under the matching `arch` os_override: reverting either the
	// vars wiring or the files gate to layer.Vars()/layer.File() leaves the matching image empty.
	tagOnly := testCandy("wiring", spec.CandyModel{
		TagSections: map[string]spec.TagPkgConfig{
			"arch": {
				File: map[string]spec.File{wiringArchFile: {Copy: "etc/arch.conf"}},
				Vars: map[string]string{"MODE": "arch", "ARCH_ONLY": "yes"},
			},
		},
	}, spec.CandyView{Name: "wiring"})
	g := &Generator{
		Candies:  map[string]CandyModel{"wiring": tagOnly},
		BuildDir: t.TempDir(),
	}

	var arch strings.Builder
	if _, err := g.WriteCandySteps(&arch, "wiring", wiringImage("arch-box", "arch"), false); err != nil {
		t.Fatalf("WriteCandySteps(arch): %v", err)
	}
	for _, want := range []string{`ENV MODE="arch"`, `ENV ARCH_ONLY="yes"`, wiringArchFile} {
		if !strings.Contains(arch.String(), want) {
			t.Errorf("arch steps missing %q:\n%s", want, arch.String())
		}
	}

	var fedora strings.Builder
	if _, err := g.WriteCandySteps(&fedora, "wiring", wiringImage("fedora-box", "fedora"), false); err != nil {
		t.Fatalf("WriteCandySteps(fedora): %v", err)
	}
	for _, reject := range []string{wiringArchFile, `ENV MODE="arch"`, "ARCH_ONLY"} {
		if strings.Contains(fedora.String(), reject) {
			t.Errorf("fedora steps carry %q, want the non-matching os_override content absent:\n%s", reject, fedora.String())
		}
	}
}

func TestEmitContent_OSOverrideFilePerImage(t *testing.T) {
	layer := wiringCandy()
	g := &Generator{Dir: t.TempDir()}

	var arch strings.Builder
	if _, err := g.emitContent(&arch, layer, wiringImage("arch-box", "arch"), t.TempDir(), ".build/wiring"); err != nil {
		t.Fatalf("emitContent(arch): %v", err)
	}
	for _, want := range []string{wiringBaseFile, wiringArchFile} {
		if !strings.Contains(arch.String(), want) {
			t.Errorf("arch content missing %q:\n%s", want, arch.String())
		}
	}

	var fedora strings.Builder
	if _, err := g.emitContent(&fedora, layer, wiringImage("fedora-box", "fedora"), t.TempDir(), ".build/wiring"); err != nil {
		t.Fatalf("emitContent(fedora): %v", err)
	}
	if !strings.Contains(fedora.String(), wiringBaseFile) {
		t.Errorf("fedora content missing the base file %q:\n%s", wiringBaseFile, fedora.String())
	}
	if strings.Contains(fedora.String(), wiringArchFile) {
		t.Errorf("fedora content carries the arch file:\n%s", fedora.String())
	}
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

func TestWriteCandyEnv_OSOverridePathAppendPerImage(t *testing.T) {
	g := &Generator{Candies: map[string]CandyModel{"wiring": wiringCandy()}}

	var arch strings.Builder
	g.WriteCandyEnv(&arch, []string{"wiring"}, wiringImage("arch-box", "arch"))
	if !strings.Contains(arch.String(), `ENV PATH="/opt/base/bin:/opt/arch/bin:${PATH}"`) {
		t.Errorf("arch env missing the resolved path_append:\n%s", arch.String())
	}
	if !strings.Contains(arch.String(), `ENV BASE_ENV="1"`) {
		t.Errorf("arch env missing the base env var:\n%s", arch.String())
	}

	var fedora strings.Builder
	g.WriteCandyEnv(&fedora, []string{"wiring"}, wiringImage("fedora-box", "fedora"))
	if !strings.Contains(fedora.String(), `ENV PATH="/opt/base/bin:${PATH}"`) {
		t.Errorf("fedora env missing the base path_append:\n%s", fedora.String())
	}
	if strings.Contains(fedora.String(), "/opt/arch/bin") {
		t.Errorf("fedora env carries the arch path_append:\n%s", fedora.String())
	}
}

func TestBuildBakedMetadata_OSOverrideContentPerImage(t *testing.T) {
	newGen := func(box string, distros ...string) *Generator {
		g := NewRenderGenerator()
		g.Config = boxCfg(map[string][]string{box: {"wiring"}})
		g.Candies = map[string]CandyModel{"wiring": wiringCandy()}
		g.InitConfig = &spec.InitConfig{Init: map[string]*spec.ResolvedInit{
			"supervisord": {
				CandyFields:   []string{"service"},
				LabelKey:      "ai.opencharly.service",
				ServiceSchema: &spec.InitServiceSchema{ServiceTemplate: "[program:{{.Name}}]"},
			},
		}}
		g.Boxes = map[string]*buildkit.ResolvedBox{box: wiringImage(box, distros...)}
		return g
	}

	arch := newGen("arch-box", "arch")
	meta, err := arch.buildBakedMetadata("arch-box", []string{"wiring"})
	if err != nil {
		t.Fatalf("buildBakedMetadata(arch): %v", err)
	}
	if meta.Description == nil || len(meta.Description.Candy) != 1 {
		t.Fatalf("arch description = %+v, want one candy", meta.Description)
	}
	if vars := meta.Description.Candy[0].Vars; vars["MODE"] != "arch" || vars["ARCH_ONLY"] != "yes" {
		t.Errorf("arch description vars = %v, want the arch os_override vars", vars)
	}
	haveArchSvc, haveBaseSvc := false, false
	for _, svc := range meta.Service {
		switch svc.Name {
		case "arch-svc":
			haveArchSvc = true
		case "base-svc":
			haveBaseSvc = true
		}
	}
	if !haveArchSvc || !haveBaseSvc {
		t.Errorf("arch services = %+v, want base-svc and arch-svc", meta.Service)
	}
	if meta.EnvCandy["BASE_ENV"] != "1" {
		t.Errorf("arch EnvCandy = %v, want the base env var", meta.EnvCandy)
	}
	if got := strings.Join(meta.PathAppend, ":"); got != "/opt/base/bin:/opt/arch/bin" {
		t.Errorf("arch PathAppend = %q, want the base and arch path_append", got)
	}
	volumes := map[string]string{}
	for _, v := range meta.Volume {
		volumes[v.Name] = v.Path
	}
	if volumes["base-data"] != "/data/base" || volumes["arch-data"] != "/data/arch" {
		t.Errorf("arch volumes = %v, want the base and arch mount points", volumes)
	}

	fedora := newGen("fedora-box", "fedora")
	meta, err = fedora.buildBakedMetadata("fedora-box", []string{"wiring"})
	if err != nil {
		t.Fatalf("buildBakedMetadata(fedora): %v", err)
	}
	if meta.Description == nil || len(meta.Description.Candy) != 1 {
		t.Fatalf("fedora description = %+v, want one candy", meta.Description)
	}
	if vars := meta.Description.Candy[0].Vars; vars["MODE"] != "base" {
		t.Errorf("fedora description MODE = %q, want base", vars["MODE"])
	} else if _, ok := vars["ARCH_ONLY"]; ok {
		t.Errorf("fedora description carries ARCH_ONLY: %v", vars)
	}
	for _, svc := range meta.Service {
		if svc.Name == "arch-svc" {
			t.Errorf("fedora services carry arch-svc: %+v", meta.Service)
		}
	}
	if len(meta.Service) != 1 || meta.Service[0].Name != "base-svc" {
		t.Errorf("fedora services = %+v, want only base-svc", meta.Service)
	}
	if got := strings.Join(meta.PathAppend, ":"); got != "/opt/base/bin" {
		t.Errorf("fedora PathAppend = %q, want only the base path_append", got)
	}
	volumes = map[string]string{}
	for _, v := range meta.Volume {
		volumes[v.Name] = v.Path
	}
	if len(volumes) != 1 || volumes["base-data"] != "/data/base" {
		t.Errorf("fedora volumes = %v, want only the base mount point", volumes)
	}
}
