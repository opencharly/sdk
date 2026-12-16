package deploykit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

// init_scope_test.go — init selection reads each candy's #Content resolved for the image. A
// service declared only under an `os_override:` tag section selects that init on the image whose
// tag chain matches the section and on no other image. The fixtures carry the scan-time
// InitSystems map PopulateCandyInitSystem fills, so the unmodified scan-time reader selects the
// init for every image and the per-image assertions fail without the image-scoped reader.

// archOnlyInitServiceCandy declares a service only under `os_override.arch`, and the scan-time
// InitSystems map for the init systems the tagged service triggers.
func archOnlyInitServiceCandy(inits ...string) CandyModel {
	triggers := map[string]bool{}
	for _, initName := range inits {
		triggers[initName] = true
	}
	return NewSpecCandyModel(
		spec.CandyModel{
			Name: "svc",
			TagSections: map[string]spec.TagPkgConfig{
				"arch": {Service: map[string]spec.Service{
					"arch-svc": {Exec: "arch-svc run"},
				}},
			},
		},
		spec.CandyView{Name: "svc", InitSystems: triggers},
	)
}

// baseInitServiceCandy declares a base exec service, which every image resolves.
func baseInitServiceCandy(inits ...string) CandyModel {
	triggers := map[string]bool{}
	for _, initName := range inits {
		triggers[initName] = true
	}
	return NewSpecCandyModel(
		spec.CandyModel{
			Name:    "svc",
			Service: rawbody.Encode(map[string]spec.Service{"base-svc": {Exec: "base-svc run"}}, "service"),
		},
		spec.CandyView{Name: "svc", InitSystems: triggers},
	)
}

func initScopeBoxImage(name, distro string) *ResolvedBox {
	return &ResolvedBox{ResolvedBox: spec.ResolvedBox{
		Name:           name,
		Base:           "scratch",
		IsExternalBase: true,
		Distro:         []string{distro},
		User:           "user",
		UID:            1000,
		GID:            1000,
		Home:           "/home/user",
		Tag:            "test",
		Candy:          []string{"svc"},
	}}
}

func supervisordInitDef() *spec.ResolvedInit {
	return &spec.ResolvedInit{
		CandyFields:   []string{"service"},
		LabelKey:      "ai.opencharly.service",
		ServiceSchema: &spec.InitServiceSchema{ServiceTemplate: "[program:{{.Name}}]\ncommand={{.Exec}}\n"},
	}
}

func newInitScopeGenerator(t *testing.T, initCfg *spec.InitConfig, layers map[string]CandyModel, boxes ...*ResolvedBox) *Generator {
	t.Helper()
	boxMap := make(map[string]*ResolvedBox, len(boxes))
	boxCandies := make(map[string][]string, len(boxes))
	for _, img := range boxes {
		boxMap[img.Name] = img
		boxCandies[img.Name] = []string{"svc"}
	}
	return &Generator{
		Config:     boxCfg(boxCandies),
		Candies:    layers,
		InitConfig: initCfg,
		Boxes:      boxMap,
		Dir:        t.TempDir(),
		BuildDir:   t.TempDir(),
	}
}

// TestRenderPrepBox_InitSelectionFollowsImageResolvedServices proves the real render-prep path
// selects an init whose only service is under `os_override.arch` on the arch image and selects no
// init on the fedora image, and that the baked label carries the same per-image answer.
func TestRenderPrepBox_InitSelectionFollowsImageResolvedServices(t *testing.T) {
	initCfg := &spec.InitConfig{Init: map[string]*spec.ResolvedInit{
		"supervisord": supervisordInitDef(),
	}}
	layers := map[string]CandyModel{"svc": archOnlyInitServiceCandy("supervisord")}
	arch := initScopeBoxImage("arch-box", "arch")
	fedora := initScopeBoxImage("fedora-box", "fedora")
	g := newInitScopeGenerator(t, initCfg, layers, arch, fedora)

	if err := g.RenderPrepBox("arch-box"); err != nil {
		t.Fatalf("RenderPrepBox(arch-box): %v", err)
	}
	if arch.ActiveInits["supervisord"] == nil {
		t.Errorf("arch ActiveInits = %v, want supervisord selected by the arch os_override service", arch.ActiveInits)
	}
	if arch.InitSystem != "supervisord" || arch.InitDef == nil {
		t.Errorf("arch InitSystem/InitDef = %q/%v, want supervisord", arch.InitSystem, arch.InitDef)
	}
	if arch.BakedMetadata == nil || arch.BakedMetadata.Init != "supervisord" {
		t.Fatalf("arch BakedMetadata = %+v, want Init=supervisord", arch.BakedMetadata)
	}
	if !slices.Contains(arch.BakedMetadata.ServiceNames, "svc") {
		t.Errorf("arch ServiceNames = %v, want svc as a service provider of supervisord", arch.BakedMetadata.ServiceNames)
	}

	if err := g.RenderPrepBox("fedora-box"); err != nil {
		t.Fatalf("RenderPrepBox(fedora-box): %v", err)
	}
	if len(fedora.ActiveInits) != 0 {
		t.Errorf("fedora ActiveInits = %v, want none (the arch os_override service does not resolve)", fedora.ActiveInits)
	}
	if fedora.InitSystem != "" || fedora.InitDef != nil {
		t.Errorf("fedora InitSystem/InitDef = %q/%v, want none", fedora.InitSystem, fedora.InitDef)
	}
	if fedora.BakedMetadata == nil {
		t.Fatal("fedora BakedMetadata is nil")
	}
	if fedora.BakedMetadata.Init != "" {
		t.Errorf("fedora BakedMetadata.Init = %q, want empty", fedora.BakedMetadata.Init)
	}
	if len(fedora.BakedMetadata.ServiceNames) != 0 {
		t.Errorf("fedora ServiceNames = %v, want none", fedora.BakedMetadata.ServiceNames)
	}
}

// TestRenderPrepBox_BaseServiceTriggersInitOnEveryImage is the control: a base exec service
// resolves for every image, so every image selects the init.
func TestRenderPrepBox_BaseServiceTriggersInitOnEveryImage(t *testing.T) {
	initCfg := &spec.InitConfig{Init: map[string]*spec.ResolvedInit{
		"supervisord": supervisordInitDef(),
	}}
	layers := map[string]CandyModel{"svc": baseInitServiceCandy("supervisord")}
	arch := initScopeBoxImage("arch-box", "arch")
	fedora := initScopeBoxImage("fedora-box", "fedora")
	g := newInitScopeGenerator(t, initCfg, layers, arch, fedora)

	for _, name := range []string{"arch-box", "fedora-box"} {
		if err := g.RenderPrepBox(name); err != nil {
			t.Fatalf("RenderPrepBox(%s): %v", name, err)
		}
		img := g.Boxes[name]
		if img.ActiveInits["supervisord"] == nil {
			t.Errorf("%s ActiveInits = %v, want supervisord", name, img.ActiveInits)
		}
		if img.InitSystem != "supervisord" {
			t.Errorf("%s InitSystem = %q, want supervisord", name, img.InitSystem)
		}
		if img.BakedMetadata == nil || img.BakedMetadata.Init != "supervisord" {
			t.Errorf("%s BakedMetadata.Init = %v, want supervisord", name, img.BakedMetadata)
		}
		if img.BakedMetadata == nil || !slices.Contains(img.BakedMetadata.ServiceNames, "svc") {
			t.Errorf("%s ServiceNames = %v, want svc", name, img.BakedMetadata)
		}
	}
}

// packagedArchOnlyInitServiceCandy declares a packaged service (no exec) only under
// `os_override.arch`.
func packagedArchOnlyInitServiceCandy(inits ...string) CandyModel {
	triggers := map[string]bool{}
	for _, initName := range inits {
		triggers[initName] = true
	}
	return NewSpecCandyModel(
		spec.CandyModel{
			Name: "svc",
			TagSections: map[string]spec.TagPkgConfig{
				"arch": {Service: map[string]spec.Service{
					"arch.socket": {Scope: "system"},
				}},
			},
		},
		spec.CandyView{Name: "svc", InitSystems: triggers},
	)
}

// TestRenderPrepBox_PackagedServiceTriggersOnlySupportingInit proves a packaged service under an
// os_override selects only an init whose ServiceSchema.SupportsPackaged is set, per image.
func TestRenderPrepBox_PackagedServiceTriggersOnlySupportingInit(t *testing.T) {
	packagedSupported := &spec.ResolvedInit{
		CandyFields:   []string{"service"},
		ServiceSchema: &spec.InitServiceSchema{SupportsPackaged: true},
	}
	packagedUnsupported := supervisordInitDef()
	layers := map[string]CandyModel{"svc": packagedArchOnlyInitServiceCandy("systemd")}

	t.Run("matching image selects the packaged-supporting init", func(t *testing.T) {
		initCfg := &spec.InitConfig{Init: map[string]*spec.ResolvedInit{
			"systemd":     packagedSupported,
			"supervisord": packagedUnsupported,
		}}
		arch := initScopeBoxImage("arch-box", "arch")
		fedora := initScopeBoxImage("fedora-box", "fedora")
		g := newInitScopeGenerator(t, initCfg, layers, arch, fedora)

		if err := g.RenderPrepBox("arch-box"); err != nil {
			t.Fatalf("RenderPrepBox(arch-box): %v", err)
		}
		if arch.ActiveInits["systemd"] == nil {
			t.Errorf("arch ActiveInits = %v, want systemd", arch.ActiveInits)
		}
		if arch.ActiveInits["supervisord"] != nil {
			t.Errorf("arch ActiveInits = %v, want supervisord absent (no SupportsPackaged)", arch.ActiveInits)
		}
		if arch.InitSystem != "systemd" {
			t.Errorf("arch InitSystem = %q, want systemd", arch.InitSystem)
		}

		if err := g.RenderPrepBox("fedora-box"); err != nil {
			t.Fatalf("RenderPrepBox(fedora-box): %v", err)
		}
		if len(fedora.ActiveInits) != 0 || fedora.InitSystem != "" {
			t.Errorf("fedora ActiveInits/InitSystem = %v/%q, want none", fedora.ActiveInits, fedora.InitSystem)
		}
	})

	t.Run("packaged-unsupported init is not triggered", func(t *testing.T) {
		initCfg := &spec.InitConfig{Init: map[string]*spec.ResolvedInit{
			"supervisord": packagedUnsupported,
		}}
		arch := initScopeBoxImage("arch-box", "arch")
		g := newInitScopeGenerator(t, initCfg, layers, arch)
		g.Config = boxCfg(map[string][]string{"arch-box": {"svc"}})

		if err := g.RenderPrepBox("arch-box"); err != nil {
			t.Fatalf("RenderPrepBox(arch-box): %v", err)
		}
		if len(arch.ActiveInits) != 0 || arch.InitSystem != "" {
			t.Errorf("arch ActiveInits/InitSystem = %v/%q, want none for a packaged-only service and a non-packaged init",
				arch.ActiveInits, arch.InitSystem)
		}
	})
}

func archAndFedoraPluginKinds() map[string]map[string]json.RawMessage {
	return map[string]map[string]json.RawMessage{
		"source": {
			"fedora-image": json.RawMessage(`{"description":"Fedora base image","oci":"quay.io/fedora/fedora:43","os":"fedora"}`),
			"arch-image":   json.RawMessage(`{"description":"Arch base image","oci":"docker.io/archlinux:latest","os":"arch"}`),
		},
		"os": {
			"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf"}`),
			"arch":   json.RawMessage(`{"description":"Arch Linux","family":"arch","package_manager":"pacman"}`),
		},
	}
}

// TestInjectInitDependsCandy_ImageScopedService proves InjectInitDependsCandy resolves each box's
// image from its from: chain: a box whose only init trigger is an `os_override.arch` service gets
// the depends candy only when its image selects the arch tag.
func TestInjectInitDependsCandy_ImageScopedService(t *testing.T) {
	cfg := &spec.Config{Box: spec.BoxMap{}, PluginKinds: archAndFedoraPluginKinds()}
	cfg.SetBox("arch-box", spec.BoxConfig{From: "arch-image", Require: []spec.CandyRef{"svc"}})
	cfg.SetBox("fedora-box", spec.BoxConfig{From: "fedora-image", Require: []spec.CandyRef{"svc"}})
	layers := map[string]CandyModel{
		"svc":         archOnlyInitServiceCandy("supervisord"),
		"supervisord": plainCandy("supervisord"),
	}

	InjectInitDependsCandy(cfg, layers, initVocabFixture())

	if got := boxCandy(t, cfg, "arch-box"); len(got) != 2 || got[0] != "supervisord" || got[1] != "svc" {
		t.Fatalf("arch-box candy list = %v, want supervisord injected before svc", got)
	}
	if got := boxCandy(t, cfg, "fedora-box"); len(got) != 1 || got[0] != "svc" {
		t.Fatalf("fedora-box candy list = %v, want untouched (arch os_override service does not resolve)", got)
	}
}

// TestEmitInitFragmentStages_OSOverrideServicePerImage proves the fragment stage is emitted for
// the image whose resolved services trigger the init and omitted for the image that resolves none.
func TestEmitInitFragmentStages_OSOverrideServicePerImage(t *testing.T) {
	def := &spec.ResolvedInit{
		Model:       "fragment_assembly",
		FragmentDir: "supervisor",
		StageName:   "supervisord-fragments",
		CandyFields: []string{"service"},
		ServiceSchema: &spec.InitServiceSchema{
			ServiceTemplate: "[program:{{.Name}}]\ncommand={{.Exec}}\n",
		},
	}
	arch := initScopeBoxImage("arch-box", "arch")
	fedora := initScopeBoxImage("fedora-box", "fedora")
	g := &Generator{
		BuildDir:      t.TempDir(),
		Candies:       map[string]CandyModel{"svc": archOnlyInitServiceCandy("supervisord")},
		Boxes:         map[string]*ResolvedBox{"arch-box": arch, "fedora-box": fedora},
		RenderService: fakeRenderService,
	}
	active := map[string]*spec.ResolvedInit{"supervisord": def}

	var archBuf strings.Builder
	archHas, err := g.EmitInitFragmentStages(&archBuf, "arch-box", arch, []string{"svc"}, active)
	if err != nil {
		t.Fatalf("EmitInitFragmentStages(arch-box): %v", err)
	}
	if !archHas["supervisord"] {
		t.Errorf("arch initHasFragments = %v, want supervisord true", archHas)
	}
	if !strings.Contains(archBuf.String(), "FROM scratch AS supervisord-fragments") {
		t.Errorf("arch output missing the supervisord fragment stage:\n%s", archBuf.String())
	}
	frag, err := os.ReadFile(filepath.Join(g.BuildDir, "arch-box", "supervisor", "01-svc.conf"))
	if err != nil {
		t.Fatalf("reading arch fragment: %v", err)
	}
	if !strings.Contains(string(frag), "command=arch-svc run") {
		t.Errorf("arch fragment missing the arch os_override service:\n%s", frag)
	}

	var fedoraBuf strings.Builder
	fedoraHas, err := g.EmitInitFragmentStages(&fedoraBuf, "fedora-box", fedora, []string{"svc"}, active)
	if err != nil {
		t.Fatalf("EmitInitFragmentStages(fedora-box): %v", err)
	}
	if fedoraHas["supervisord"] {
		t.Errorf("fedora initHasFragments = %v, want supervisord false (no service resolves)", fedoraHas)
	}
	if strings.Contains(fedoraBuf.String(), "FROM scratch AS supervisord-fragments") {
		t.Errorf("fedora output carries the supervisord fragment stage:\n%s", fedoraBuf.String())
	}
	if _, err := os.Stat(filepath.Join(g.BuildDir, "fedora-box", "supervisor", "01-svc.conf")); err == nil {
		t.Error("fedora fragment file exists, want none")
	}
}

// TestInjectInitDependsCandy_UnresolvableImageIsSkipped proves the pass does not select an init
// from base-only content when a box's image cannot resolve: a base service candy on such a box
// gains no init candy.
func TestInjectInitDependsCandy_UnresolvableImageIsSkipped(t *testing.T) {
	cfg := &spec.Config{Box: spec.BoxMap{}}
	cfg.SetBox("broken", spec.BoxConfig{From: "no-such-base", Require: []spec.CandyRef{"svc"}})
	layers := map[string]CandyModel{
		"svc":         serviceCandy("svc", "supervisord"),
		"supervisord": plainCandy("supervisord"),
	}
	InjectInitDependsCandy(cfg, layers, initVocabFixture())
	if got := boxCandy(t, cfg, "broken"); len(got) != 1 || got[0] != "svc" {
		t.Fatalf("broken box candy list = %v, want untouched (image cannot resolve, no base-only selection)", got)
	}
}
