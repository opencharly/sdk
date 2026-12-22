package loaderkit

import (
	"context"
	"reflect"
	"testing"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// contentCascadeFixture is the authored candy used by the per-tag #Content tests: every #Content
// field is declared at the candy level (the least-specific base) and again in one or both
// `os_override:` sections (arch = family, cachyos = exact node), with shared keys to prove the
// most specific level wins and base-only keys to prove the fallback.
const contentCascadeFixture = `name: content-candy
description: per-tag content fixture
file:
  /etc/base.conf: {content: "base"}
  /etc/shared.conf: {content: "base-shared"}
path_append:
  - /opt/base/bin
var:
  MODE: base
  KEEP: base-only
service:
  shared-svc: {scope: system}
user:
  app: {uid: 1000}
mount:
  data: {path: /data/base}
export:
  conf: {path: /etc/base.conf}
package_repo:
  tools:
    url: https://base.invalid/repo
step:
  - run: probe
    command: echo probe
os_override:
  arch:
    file:
      /etc/shared.conf: {content: "arch-shared"}
      /etc/arch.conf: {content: "arch"}
    path_append:
      - /opt/arch/bin
      - /opt/base/bin
    var:
      MODE: arch
      ARCH_ONLY: family
    service:
      shared-svc: {scope: user}
      arch-svc: {scope: system}
    user:
      app: {uid: 2000}
      arch-user: {uid: 2001}
    mount:
      data: {path: /data/arch}
      arch-data: {path: /data/arch-only}
    export:
      conf: {path: /etc/arch.conf}
      arch-export: {path: /etc/arch-extra.conf}
    package_repo:
      tools:
        url: https://arch.invalid/repo
  cachyos:
    file:
      /etc/shared.conf: {content: "cachy-shared"}
      /etc/cachy.conf: {content: "cachy"}
    var:
      MODE: cachy
    service:
      cachy-svc: {scope: system}
    user:
      app: {uid: 3000}
    mount:
      data: {path: /data/cachy}
    export:
      conf: {path: /etc/cachy.conf}
    package_repo:
      tools:
        url: https://cachy.invalid/repo
`

func contentCascadeCandy(t *testing.T) (spec.CandyModel, deploykit.CandyModel) {
	t.Helper()
	var ly spec.CandyYAML
	if err := yaml.Unmarshal([]byte(contentCascadeFixture), &ly); err != nil {
		t.Fatal(err)
	}
	// The production load path CUE-decodes the document against the signed schema; prove the
	// per-tag #Content fields survive that decode too (an os_override section is #Content).
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(contentCascadeFixture), &doc); err != nil {
		t.Fatal(err)
	}
	var viaCUE spec.CandyYAML
	if err := DecodeEntityViaCUE(&doc, reflect.TypeOf(spec.CandyYAML{}), &viaCUE, "content-candy"); err != nil {
		t.Fatalf("CUE decode: %v", err)
	}
	if viaCUE.OSOverride["cachyos"].File["/etc/cachy.conf"].Content == nil {
		t.Fatalf("CUE-decoded os_override cachyos file = %#v, want /etc/cachy.conf carried", viaCUE.OSOverride["cachyos"].File)
	}
	m, v, _, err := ScanInlineCandy("content-candy", t.TempDir(), &ly)
	if err != nil {
		t.Fatal(err)
	}
	return m, deploykit.NewSpecCandyModel(m, v)
}

// TestScanInlineCandy_OSOverrideContentCarried proves an `os_override:` section's #Content is
// carried on its TagPkgConfig section (not dropped at load) and the candy-level #Content is the
// base section; a loader that keeps only Package/Managers/raw repo fails it.
func TestScanInlineCandy_OSOverrideContentCarried(t *testing.T) {
	m, _ := contentCascadeCandy(t)

	if got := m.TagSections["arch"]; len(got.File) != 2 || got.File["/etc/arch.conf"].Content == nil {
		t.Errorf("arch TagPkgConfig.File = %#v, want /etc/arch.conf and /etc/shared.conf", got.File)
	}
	if got := m.TagSections["arch"]; len(got.Vars) != 2 || got.Vars["MODE"] != "arch" {
		t.Errorf("arch TagPkgConfig.Vars = %#v, want MODE=arch and ARCH_ONLY", got.Vars)
	}
	if got := m.TagSections["arch"]; len(got.Service) != 2 || got.Service["arch-svc"].Exec != "" {
		t.Errorf("arch TagPkgConfig.Service = %#v, want shared-svc and arch-svc", got.Service)
	}
	if got := m.TagSections["arch"]; len(got.User) != 2 || got.User["arch-user"].Uid != 2001 {
		t.Errorf("arch TagPkgConfig.User = %#v, want app and arch-user uid 2001", got.User)
	}
	if got := m.TagSections["arch"]; len(got.Mount) != 2 || got.Mount["arch-data"].Path != "/data/arch-only" {
		t.Errorf("arch TagPkgConfig.Mount = %#v, want data and arch-data", got.Mount)
	}
	if got := m.TagSections["arch"]; len(got.Export) != 2 || got.Export["arch-export"].Path != "/etc/arch-extra.conf" {
		t.Errorf("arch TagPkgConfig.Export = %#v, want conf and arch-export", got.Export)
	}
	if got := m.TagSections["arch"]; !reflect.DeepEqual(got.PathAppend, []string{"/opt/arch/bin", "/opt/base/bin"}) {
		t.Errorf("arch TagPkgConfig.PathAppend = %v, want the authored entries", got.PathAppend)
	}
	if got := m.TagSections["arch"]; got.PackageRepo["tools"].Url != "https://arch.invalid/repo" {
		t.Errorf("arch TagPkgConfig.PackageRepo = %#v, want tools url", got.PackageRepo)
	}
	if got, want := m.TagSections["arch"].Raw["repo"], []map[string]any{{"name": "tools", "url": "https://arch.invalid/repo"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("arch Raw[repo] = %#v, want %#v (the package-surface reader is unchanged)", got, want)
	}

	base, ok := m.TagSections[deploykit.PackageBaseSection]
	if !ok {
		t.Fatalf("TagSections[%q] missing: the candy-level #Content has no base section", deploykit.PackageBaseSection)
	}
	if base.File["/etc/base.conf"].Content == nil || base.Vars["MODE"] != "base" ||
		base.User["app"].Uid != 1000 || base.Mount["data"].Path != "/data/base" ||
		base.Export["conf"].Path != "/etc/base.conf" || base.PackageRepo["tools"].Url != "https://base.invalid/repo" {
		t.Errorf("base TagPkgConfig = %#v, want the candy-level #Content", base)
	}
	if got := m.File["/etc/base.conf"].Content; got == nil || *got != "base" {
		t.Errorf("CandyModel.File = %#v, want the candy-level file projected onto the model", m.File)
	}
}

func cascadeImages() (cachy, arch, fedora *deploykit.ResolvedBox) {
	cachy = &deploykit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "cachy", Distro: []string{"cachyos", "arch"}, Pkg: "pac"}}
	arch = &deploykit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "arch", Distro: []string{"arch"}, Pkg: "pac"}}
	fedora = &deploykit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "fedora", Distro: []string{"fedora:43", "fedora"}, Pkg: "rpm"}}
	return cachy, arch, fedora
}

func fileContent(f spec.File) string {
	if f.Content == nil {
		return ""
	}
	return *f.Content
}

// TestResolveContent_OSOverridePrecedence proves the content cascade follows the package
// cascade: the base is least specific, then the image's distro chain least → most specific, with
// the most specific matching tag winning per key (base < family arch < exact node cachyos) and
// non-matching sections never contributing.
func TestResolveContent_OSOverridePrecedence(t *testing.T) {
	_, model := contentCascadeCandy(t)
	cachy, _, _ := cascadeImages()
	content := deploykit.ResolveContent(model, cachy)

	if got := fileContent(content.Files["/etc/shared.conf"]); got != "cachy-shared" {
		t.Errorf("cachy /etc/shared.conf = %q, want cachy-shared (exact node beats family beats base)", got)
	}
	if content.Files["/etc/arch.conf"].Content == nil || content.Files["/etc/cachy.conf"].Content == nil || content.Files["/etc/base.conf"].Content == nil {
		t.Errorf("cachy files = %#v, want base, family and exact-node files", content.Files)
	}
	if got := content.Vars; got["MODE"] != "cachy" || got["KEEP"] != "base-only" || got["ARCH_ONLY"] != "family" {
		t.Errorf("cachy vars = %v, want MODE=cachy, base fallback KEEP, family ARCH_ONLY", got)
	}
	if got := content.Services; got["shared-svc"].Scope != "user" || got["arch-svc"].Exec != "" || got["cachy-svc"].Exec != "" {
		t.Errorf("cachy services = %#v, want family shared-svc scope user plus arch/cachy services", got)
	}
	if got := content.Users; got["app"].Uid != 3000 || got["arch-user"].Uid != 2001 {
		t.Errorf("cachy users = %#v, want exact-node app uid 3000 and family arch-user", got)
	}
	if got := content.Mounts; got["data"].Path != "/data/cachy" || got["arch-data"].Path != "/data/arch-only" {
		t.Errorf("cachy mounts = %#v, want exact-node data and family arch-data", got)
	}
	if got := content.Exports; got["conf"].Path != "/etc/cachy.conf" || got["arch-export"].Path != "/etc/arch-extra.conf" {
		t.Errorf("cachy exports = %#v, want exact-node conf and family arch-export", got)
	}
	if got, want := content.PathAppend, []string{"/opt/base/bin", "/opt/arch/bin"}; !reflect.DeepEqual(got, want) {
		t.Errorf("cachy path_append = %v, want %v (base then family, deduped)", got, want)
	}
	if got := content.PackageRepos["tools"].Url; got != "https://cachy.invalid/repo" {
		t.Errorf("cachy package_repo tools = %q, want the exact-node repo", got)
	}
}

// TestResolveContent_FamilyAndBaseFallback proves the family section covers a family image
// without leaking the exact node's content, and a non-matching image resolves the base alone.
func TestResolveContent_FamilyAndBaseFallback(t *testing.T) {
	_, model := contentCascadeCandy(t)
	_, arch, fedora := cascadeImages()

	archContent := deploykit.ResolveContent(model, arch)
	if got := fileContent(archContent.Files["/etc/shared.conf"]); got != "arch-shared" {
		t.Errorf("arch /etc/shared.conf = %q, want arch-shared", got)
	}
	if _, ok := archContent.Files["/etc/cachy.conf"]; ok {
		t.Errorf("arch resolved the cachyos-only file: %#v", archContent.Files)
	}
	if archContent.Vars["MODE"] != "arch" {
		t.Errorf("arch MODE = %q, want arch", archContent.Vars["MODE"])
	}

	fedoraContent := deploykit.ResolveContent(model, fedora)
	if got := fileContent(fedoraContent.Files["/etc/shared.conf"]); got != "base-shared" {
		t.Errorf("fedora /etc/shared.conf = %q, want base-shared", got)
	}
	if len(fedoraContent.Files) != 2 {
		t.Errorf("fedora files = %#v, want only the two base files", fedoraContent.Files)
	}
	if len(fedoraContent.Services) != 1 || fedoraContent.Services["shared-svc"].Scope != "system" {
		t.Errorf("fedora services = %#v, want only the base shared-svc", fedoraContent.Services)
	}
	if len(fedoraContent.PathAppend) != 1 || fedoraContent.PathAppend[0] != "/opt/base/bin" {
		t.Errorf("fedora path_append = %v, want only /opt/base/bin", fedoraContent.PathAppend)
	}
	if fedoraContent.Vars["MODE"] != "base" || fedoraContent.Users["app"].Uid != 1000 ||
		fedoraContent.Mounts["data"].Path != "/data/base" || fedoraContent.Exports["conf"].Path != "/etc/base.conf" {
		t.Errorf("fedora content = %+v, want the base values", fedoraContent)
	}
}

func compiledFileSteps(t *testing.T, model deploykit.CandyModel, img *deploykit.ResolvedBox) map[string]*spec.FileStep {
	t.Helper()
	out := map[string]*spec.FileStep{}
	for _, step := range deploykit.CompileFileSteps(model, img, deploykit.HostContext{}) {
		if fs, ok := step.(*spec.FileStep); ok {
			out[fs.Dest] = fs
		}
	}
	return out
}

// TestCompiledContent_FileStepsPerTag proves CompileFileSteps carries the resolved per-tag files
// for a matching image and none of its non-matching sections.
func TestCompiledContent_FileStepsPerTag(t *testing.T) {
	_, model := contentCascadeCandy(t)
	cachy, _, fedora := cascadeImages()

	cachyFiles := compiledFileSteps(t, model, cachy)
	if got := cachyFiles["/etc/shared.conf"]; got == nil || fileContent(got.File) != "cachy-shared" {
		t.Fatalf("cachy compiled file step /etc/shared.conf = %#v, want cachy-shared", got)
	}
	if cachyFiles["/etc/arch.conf"] == nil || cachyFiles["/etc/cachy.conf"] == nil {
		t.Errorf("cachy compiled file steps = %v, want the family and exact-node files", cachyFiles)
	}
	fedoraFiles := compiledFileSteps(t, model, fedora)
	if got := fedoraFiles["/etc/shared.conf"]; got == nil || fileContent(got.File) != "base-shared" {
		t.Fatalf("fedora compiled file step /etc/shared.conf = %#v, want base-shared", got)
	}
	if fedoraFiles["/etc/arch.conf"] != nil || fedoraFiles["/etc/cachy.conf"] != nil {
		t.Errorf("fedora compiled steps = %v, want no arch/cachy file", fedoraFiles)
	}
}

func compiledServiceSteps(t *testing.T, model deploykit.CandyModel, img *deploykit.ResolvedBox) map[string]*spec.ServicePackagedStep {
	t.Helper()
	out := map[string]*spec.ServicePackagedStep{}
	steps, err := deploykit.CompileServiceSteps(context.Background(), nil, model, img, deploykit.HostContext{MachineVenue: true})
	if err != nil {
		t.Fatalf("CompileServiceSteps: %v", err)
	}
	for _, step := range steps {
		if ss, ok := step.(*spec.ServicePackagedStep); ok {
			out[ss.Unit] = ss
		}
	}
	return out
}

// TestCompiledContent_ServiceStepsPerTag proves CompileServiceSteps lowers the resolved services
// per image: the family override of the base service and the family/exact additions reach the
// matching image only.
func TestCompiledContent_ServiceStepsPerTag(t *testing.T) {
	_, model := contentCascadeCandy(t)
	cachy, _, fedora := cascadeImages()

	cachySvcs := compiledServiceSteps(t, model, cachy)
	if cachySvcs["shared-svc.service"] == nil || cachySvcs["arch-svc.service"] == nil || cachySvcs["cachy-svc.service"] == nil {
		t.Errorf("cachy compiled service steps = %v, want shared/arch/cachy services", cachySvcs)
	}
	if cachySvcs["shared-svc.service"] != nil && cachySvcs["shared-svc.service"].TargetScope != spec.ScopeUser {
		t.Errorf("cachy shared-svc scope = %v, want user (family override of the base)", cachySvcs["shared-svc.service"].TargetScope)
	}
	fedoraSvcs := compiledServiceSteps(t, model, fedora)
	if len(fedoraSvcs) != 1 || fedoraSvcs["shared-svc.service"] == nil || fedoraSvcs["shared-svc.service"].TargetScope != spec.ScopeSystem {
		t.Errorf("fedora compiled service steps = %v, want only base shared-svc as system", fedoraSvcs)
	}
}

func compiledRunVars(t *testing.T, model deploykit.CandyModel, img *deploykit.ResolvedBox) map[string]string {
	t.Helper()
	steps, err := deploykit.CompileRunSteps(model, img, deploykit.HostContext{})
	if err != nil {
		t.Fatalf("CompileRunSteps: %v", err)
	}
	for _, step := range steps {
		if rs, ok := step.(*spec.RunStep); ok {
			return rs.CandyVars
		}
	}
	t.Fatalf("CompileRunSteps for %s produced no RunStep", img.Name)
	return nil
}

// TestCompiledContent_RunVarsPerTag proves the compiled RunStep carries the resolved var: map.
func TestCompiledContent_RunVarsPerTag(t *testing.T) {
	_, model := contentCascadeCandy(t)
	cachy, _, fedora := cascadeImages()

	if got := compiledRunVars(t, model, cachy); got["MODE"] != "cachy" || got["KEEP"] != "base-only" || got["ARCH_ONLY"] != "family" {
		t.Errorf("cachy run vars = %v, want MODE=cachy with base fallback and family var", got)
	}
	if got := compiledRunVars(t, model, fedora); got["MODE"] != "base" || got["ARCH_ONLY"] != "" {
		t.Errorf("fedora run vars = %v, want base MODE and no arch var", got)
	}
}

// TestCompiledContent_ShellHookAndVolumesPerTag proves the shell hook's PATH appends and the
// collected box volume mounts resolve per image.
func TestCompiledContent_ShellHookAndVolumesPerTag(t *testing.T) {
	_, model := contentCascadeCandy(t)
	cachy, _, fedora := cascadeImages()

	hook := deploykit.CompileShellHookStep(model, cachy)
	if hook == nil || !reflect.DeepEqual(hook.PathAdd, []string{"/opt/base/bin", "/opt/arch/bin"}) {
		t.Errorf("cachy shell hook = %#v, want PATH appends /opt/base/bin and /opt/arch/bin", hook)
	}
	if hook := deploykit.CompileShellHookStep(model, fedora); hook == nil || !reflect.DeepEqual(hook.PathAdd, []string{"/opt/base/bin"}) {
		t.Errorf("fedora shell hook = %#v, want only /opt/base/bin", hook)
	}

	cfg := &spec.Config{Box: spec.BoxMap{"box": spec.EncodeBox(spec.BoxConfig{Require: []spec.CandyRef{"content-candy"}})}}
	layers := map[string]deploykit.CandyModel{"content-candy": model}
	volumePaths := func(img *deploykit.ResolvedBox) map[string]string {
		vols, err := deploykit.CollectBoxVolume(cfg, layers, "box", img, "/home/user", nil)
		if err != nil {
			t.Fatalf("CollectBoxVolume: %v", err)
		}
		out := map[string]string{}
		for _, v := range vols {
			out[v.VolumeName] = v.ContainerPath
		}
		return out
	}
	cachyVols := volumePaths(cachy)
	if got := cachyVols["charly-box-data"]; got != "/data/cachy" {
		t.Errorf("cachy data volume path = %q, want /data/cachy (exact node wins)", got)
	}
	if got := cachyVols["charly-box-arch-data"]; got != "/data/arch-only" {
		t.Errorf("cachy arch-data volume path = %q, want /data/arch-only", got)
	}
	fedoraVols := volumePaths(fedora)
	if len(fedoraVols) != 1 || fedoraVols["charly-box-data"] != "/data/base" {
		t.Errorf("fedora volumes = %v, want only the base data mount", fedoraVols)
	}
}

// TestPopulateCandyInitSystem_OSOverrideServiceTriggers proves a service declared only in an
// `os_override:` tag section still triggers its init at scan time, so an image that selects that
// tag assembles the init fragments the resolved service compile emits.
func TestPopulateCandyInitSystem_OSOverrideServiceTriggers(t *testing.T) {
	var ly spec.CandyYAML
	if err := yaml.Unmarshal([]byte(`name: tag-svc-only
description: only a tagged service
os_override:
  arch:
    service:
      arch-svc:
        exec: /usr/bin/arch-svc
`), &ly); err != nil {
		t.Fatal(err)
	}
	m, v, _, err := ScanInlineCandy("tag-svc-only", t.TempDir(), &ly)
	if err != nil {
		t.Fatal(err)
	}
	scanned := map[string]spec.ScannedCandy{"tag-svc-only": {Model: m, View: v}}
	initCfg := &spec.InitConfig{Init: map[string]*spec.ResolvedInit{
		"supervisord": {
			CandyFields:   []string{"service"},
			ServiceSchema: &spec.InitServiceSchema{ServiceTemplate: "[program:{{.Name}}]"},
		},
	}}
	PopulateCandyInitSystem(scanned, initCfg)
	if !scanned["tag-svc-only"].View.InitSystems["supervisord"] {
		t.Fatalf("InitSystems = %v, want supervisord triggered by the os_override service", scanned["tag-svc-only"].View.InitSystems)
	}
}
