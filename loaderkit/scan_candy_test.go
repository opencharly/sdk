package loaderkit

import (
	"reflect"
	"testing"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// TestScanInlineCandy_AgentProvideAndTerminalProfiles proves populateFromYAML carries the
// authored agent_provide:/terminal_profile: candy-manifest keys onto CandyView — the scan-time
// half of the W9 gap surfaced merging origin/main's federated control-plane commit into the
// CandyReader retype (the wrap-time half is TestSpecCandyAdapter_AgentProvideAndTerminalProfiles
// in sdk/deploykit).
func TestScanInlineCandy_AgentProvideAndTerminalProfiles(t *testing.T) {
	ly := &spec.CandyYAML{
		Name:         "agent-candy",
		AgentProvide: []spec.AgentRuntimeCapability{{Provider: "pi"}},
		TerminalProfiles: map[string]spec.TerminalProfile{
			"claude-code": {Name: "claude-code", Entrypoint: []string{"claude"}},
		},
	}

	_, v, _, err := ScanInlineCandy("agent-candy", t.TempDir(), ly)
	if err != nil {
		t.Fatal(err)
	}

	if len(v.AgentProvide) != 1 || v.AgentProvide[0].Provider != "pi" {
		t.Errorf("CandyView.AgentProvide = %v, want [{Provider: pi}]", v.AgentProvide)
	}
	tp, ok := v.TerminalProfiles["claude-code"]
	if !ok || len(tp.Entrypoint) != 1 || tp.Entrypoint[0] != "claude" {
		t.Errorf("CandyView.TerminalProfiles[\"claude-code\"] = %+v, ok=%v, want {Entrypoint: [claude]}, true", tp, ok)
	}
}

// TestScanInlineCandy_PluginRequires proves populateFromYAML carries the authored
// `plugin.requires:` list onto CandyView, the SAME way it carries the plugin's source +
// providers. Without the projection the field is inert: the resolved view (the surface the
// host's requires gate reads) would expose a plugin's providers but never its declared
// inter-plugin dependencies. The wrap-time half is
// TestSpecCandyAdapter_GetPluginRequires in sdk/deploykit.
func TestScanInlineCandy_PluginRequires(t *testing.T) {
	ly := &spec.CandyYAML{
		Name: "req-candy",
		Plugin: &spec.Plugin{
			Source:    "github.com/opencharly/plugin-example/candy/plugin-example",
			Providers: []spec.PluginCapability{"verb:example"},
			Requires: []spec.PluginRequirement{
				{Capability: "command:generate:box", Source: "github.com/opencharly/plugin-build/candy/plugin-build"},
				{Capability: "verb:enc", Optional: true},
			},
		},
	}

	_, v, _, err := ScanInlineCandy("req-candy", t.TempDir(), ly)
	if err != nil {
		t.Fatal(err)
	}

	if !v.IsPlugin {
		t.Fatal("CandyView.IsPlugin = false for a candy with a plugin: block, want true")
	}
	if len(v.PluginProviders) != 1 || v.PluginProviders[0] != "verb:example" {
		t.Errorf("CandyView.PluginProviders = %v, want [verb:example]", v.PluginProviders)
	}
	if len(v.PluginRequires) != 2 {
		t.Fatalf("CandyView.PluginRequires = %v, want 2 entries (the missing projection leaves it empty)", v.PluginRequires)
	}
	if got := v.PluginRequires[0]; got.Capability != "command:generate:box" || got.Source != "github.com/opencharly/plugin-build/candy/plugin-build" {
		t.Errorf("PluginRequires[0] = %+v, want {Capability: command:generate:box, Source: github.com/opencharly/plugin-build/candy/plugin-build}", got)
	}
	if got := v.PluginRequires[1]; got.Capability != "verb:enc" || !got.Optional {
		t.Errorf("PluginRequires[1] = %+v, want {Capability: verb:enc, Optional: true}", got)
	}
}

// TestScanInlineCandy_PackageContent proves the signed package/content projection:
// `package:` splits into its OS arm (TopPackages) and its `<manager>:<locator>` arm (the
// section Managers, never flattened to a name — a managed entry keeps its manager config),
// `package_repo:` becomes the raw repo blocks the build/deploy install contexts read, and
// `os_override:` lands on a section keyed verbatim by its exact os node name or family.
//
// It also proves the precedence the resolver applies: the candy-level content is the base,
// an os_override family section beats it, and an exact os node section beats the family
// (raw extras are most-specific-wins; packages union across levels).
func TestScanInlineCandy_PackageContent(t *testing.T) {
	const document = `name: pkg-candy
description: fixture
package:
  - git
  - name: npm:top
    config:
      option: [--legacy]
package_repo:
  tools:
    url: https://base.invalid/repo
    gpgkey: https://base.invalid/key
os_override:
  arch:
    package:
      - base
      - name: aur:demo
        config:
          option: [--nocheck]
      - name: npm:archpkg
    package_repo:
      tools:
        url: https://arch.invalid/repo
  cachyos:
    package: [cachy]
    package_repo:
      tools:
        url: https://cachyos.invalid/repo
`
	var ly spec.CandyYAML
	if err := yaml.Unmarshal([]byte(document), &ly); err != nil {
		t.Fatal(err)
	}
	// The production load path normalizes then CUE-decodes the document; prove the new
	// package arms survive it (a bare scalar name and the {name, config} manager mapping).
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(document), &doc); err != nil {
		t.Fatal(err)
	}
	var viaCUE spec.CandyYAML
	if err := DecodeEntityViaCUE(&doc, reflect.TypeOf(spec.CandyYAML{}), &viaCUE, "pkg-candy"); err != nil {
		t.Fatalf("CUE decode: %v", err)
	}
	if got := viaCUE.OSOverride["arch"].Package; len(got) != 3 || got[2].Name() != "npm:archpkg" {
		t.Fatalf("CUE-decoded arch override = %#v, want 3 entries ending in npm:archpkg", got)
	}
	m, v, _, err := ScanInlineCandy("pkg-candy", t.TempDir(), &ly)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := m.TopPackages, []string{"git"}; !reflect.DeepEqual(got, want) {
		t.Errorf("TopPackages = %v, want %v (a `aur:`/`npm:` entry is a manager package, not an OS one)", got, want)
	}
	base, ok := m.TagSections[deploykit.PackageBaseSection]
	if !ok {
		t.Fatalf("TagSections[%q] missing: the candy-level content has no section", deploykit.PackageBaseSection)
	}
	if got, want := base.Managers["npm"].Packages, []string{"top"}; !reflect.DeepEqual(got, want) {
		t.Errorf("base npm packages = %v, want %v", got, want)
	}
	if got, want := base.Managers["npm"].Raw["config"], map[string]any{"option": []any{"--legacy"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("base npm config = %#v, want %#v (the manager config must not be flattened away)", got, want)
	}
	if got, want := base.Raw["repo"], []map[string]any{{"name": "tools", "url": "https://base.invalid/repo", "gpgkey": "https://base.invalid/key"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("base repo blocks = %#v, want %#v", got, want)
	}

	arch, ok := m.TagSections["arch"]
	if !ok {
		t.Fatal("TagSections[arch] missing")
	}
	if got, want := arch.Package, []string{"base"}; !reflect.DeepEqual(got, want) {
		t.Errorf("arch packages = %v, want %v (the manager locators stay out of the OS list)", got, want)
	}
	if got, want := arch.Managers["aur"].Packages, []string{"demo"}; !reflect.DeepEqual(got, want) {
		t.Errorf("arch aur packages = %v, want %v (the builder installs the locator, not `aur:demo`)", got, want)
	}
	if got, want := arch.Managers["aur"].Raw["config"], map[string]any{"option": []any{"--nocheck"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("arch aur config = %#v, want %#v", got, want)
	}

	// The planner reads the resolved surface: a cachyos image (whose chain is
	// [cachyos, arch, pac]) sees the union of the base and both override sections, and the
	// MOST SPECIFIC repo wins — the exact node's over its family's over the base.
	img := &deploykit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Distro: []string{"cachyos", "arch"}, Pkg: "pac"}}
	model := deploykit.NewSpecCandyModel(m, v)
	pkgs, raw, matched := deploykit.ResolveCascadePackages(model, img)
	if !matched {
		t.Error("ResolveCascadePackages reported no section matched")
	}
	if got, want := pkgs, []string{"git", "base", "cachy"}; !reflect.DeepEqual(got, want) {
		t.Errorf("resolved packages = %v, want %v (base then family then exact node)", got, want)
	}
	if got, want := raw["repo"], []map[string]any{{"name": "tools", "url": "https://cachyos.invalid/repo"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("resolved repo = %#v, want %#v (the exact node beats its family)", got, want)
	}
	if got, _ := deploykit.ResolveManagerPackages(model, img, "npm"); !reflect.DeepEqual(got, []string{"top", "archpkg"}) {
		t.Errorf("resolved npm packages = %v, want [top archpkg] (base unioned with the family section)", got)
	}
	if got, _ := deploykit.ResolveManagerPackages(model, img, "aur"); !reflect.DeepEqual(got, []string{"demo"}) {
		t.Errorf("resolved aur packages = %v, want [demo]", got)
	}
}

// An authored `os_override:` key is always an ordinary os key: a key spelled `all` lands under
// "all" and is never mistaken for the candy-level base section, whose internal key cannot be an
// authored #Name.
func TestScanInlineCandy_AuthoredAllStaysAnOSKey(t *testing.T) {
	const document = `name: all-candy
description: fixture
os_override:
  all:
    package: [universal]
`
	var ly spec.CandyYAML
	if err := yaml.Unmarshal([]byte(document), &ly); err != nil {
		t.Fatal(err)
	}
	m, _, _, err := ScanInlineCandy("all-candy", t.TempDir(), &ly)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.TagSections[deploykit.PackageBaseSection]; ok {
		t.Fatalf("an authored `all:` override populated the internal base section %q", deploykit.PackageBaseSection)
	}
	if got := m.TagSections["all"].Package; len(got) != 1 || got[0] != "universal" {
		t.Fatalf("TagSections[all] = %#v, want the authored override", m.TagSections["all"])
	}
}
