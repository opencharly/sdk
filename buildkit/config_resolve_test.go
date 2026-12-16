package buildkit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// config_resolve_test.go — sdk-level coverage for the box-resolution free functions relocated out
// of charly/config.go + charly/namespace.go (FLOOR-SLIM Unit 5). Proves the moved code LIVE in the
// sdk gate (each test would FAIL without it), independent of charly's own (much larger)
// config_test.go / namespace_test.go / resolver_unify_test.go coverage.

func boxMapOf(m map[string]spec.BoxConfig) spec.BoxMap {
	out := make(spec.BoxMap, len(m))
	for k, v := range m {
		out[k] = spec.EncodeBox(v)
	}
	return out
}

// A box states its own fields (DESIGN D-DEF-2); the document's `default:` supplies only the
// registry it is published to (D-CANDY-10). Its base, distro cascade and build format come from
// the os of the source its from: chain ends at (D-SRC-2).
func TestResolveBox_OwnFieldsAndDocumentRegistry(t *testing.T) {
	cfg := &spec.Config{
		Default: &spec.DocumentDefault{ImageRegistry: "ghcr.io/test"},
		Box: boxMapOf(map[string]spec.BoxConfig{
			"base":  {From: "fedora-image", Require: []spec.CandyRef{}},
			"nofmt": {Require: []spec.CandyRef{}},
		}),
		PluginKinds: fedoraKinds(),
	}
	resolved, err := ResolveBox(cfg, "base", "2026.045.1415", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox() error = %v", err)
	}
	if resolved.Base != "quay.io/fedora/fedora:43" {
		t.Errorf("Base = %q, want quay.io/fedora/fedora:43", resolved.Base)
	}
	if !resolved.IsExternalBase {
		t.Error("IsExternalBase = false, want true (the source's oci image)")
	}
	if resolved.Pkg != "rpm" {
		t.Errorf("Pkg = %q, want rpm (dnf)", resolved.Pkg)
	}
	if got := resolved.Distro; len(got) != 2 || got[0] != "fedora:43" || got[1] != "fedora" {
		t.Errorf("Distro = %v, want [fedora:43 fedora] from the os node", got)
	}
	if resolved.Tag != "2026.045.1415" {
		t.Errorf("Tag = %q, want the calver (auto default)", resolved.Tag)
	}
	if len(resolved.Platforms) != 2 || resolved.Platforms[0] != "linux/amd64" {
		t.Errorf("Platforms = %v, want the fallback linux/amd64 + linux/arm64", resolved.Platforms)
	}
	if resolved.Registry != "ghcr.io/test" || resolved.FullTag != "ghcr.io/test/base:2026.045.1415" {
		t.Errorf("Registry/FullTag = %q / %q, want the document's default.image_registry", resolved.Registry, resolved.FullTag)
	}
	// A box that starts from nothing (no from:, not a data image) is an error rather than a
	// silently defaulted base.
	if _, err := ResolveBox(cfg, "nofmt", "v1", "", ResolveOpts{}); err == nil {
		t.Fatal("a box with no from: must be an error (no default base exists)")
	}
}

// A box is published under its OWNING document's effective `default.image_registry`, and nowhere
// else (DESIGN D-CANDY-10): a namespaced box takes its namespace's registry, and a document with
// none publishes nothing — the box resolves with no registry and a bare local name.
func TestResolveBox_RegistryIsTheOwningDocumentsImageRegistry(t *testing.T) {
	box := spec.BoxConfig{From: "fedora-image", Require: []spec.CandyRef{}}
	sub := &spec.Config{
		Default:     &spec.DocumentDefault{ImageRegistry: "ghcr.io/sub"},
		Box:         boxMapOf(map[string]spec.BoxConfig{"widget": box}),
		PluginKinds: fedoraKinds(),
	}
	bare := &spec.Config{
		Box:         boxMapOf(map[string]spec.BoxConfig{"local": box}),
		PluginKinds: fedoraKinds(),
	}
	root := &spec.Config{
		Default:     &spec.DocumentDefault{ImageRegistry: "ghcr.io/root"},
		Box:         boxMapOf(map[string]spec.BoxConfig{"app": box}),
		PluginKinds: fedoraKinds(),
		Namespaces:  map[string]*spec.Config{"sub": sub, "bare": bare},
	}
	cases := []struct{ name, registry, fullTag string }{
		{"app", "ghcr.io/root", "ghcr.io/root/app:v1"},
		{"sub.widget", "ghcr.io/sub", "ghcr.io/sub/widget:v1"},
		{"bare.local", "", "local:v1"},
	}
	for _, c := range cases {
		got, err := ResolveBox(root, c.name, "v1", "", ResolveOpts{})
		if err != nil {
			t.Fatalf("ResolveBox(%s): %v", c.name, err)
		}
		if got.Registry != c.registry || got.FullTag != c.fullTag {
			t.Errorf("ResolveBox(%s) Registry/FullTag = %q / %q, want %q / %q", c.name, got.Registry, got.FullTag, c.registry, c.fullTag)
		}
	}
}

func TestResolveBox_NotFoundAndDisabled(t *testing.T) {
	disabled := false
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"off": {From: "fedora-image", Enabled: &disabled, Require: []spec.CandyRef{}},
		}),
		PluginKinds: fedoraKinds(),
	}
	if _, err := ResolveBox(cfg, "nonexistent", "test", "", ResolveOpts{}); err == nil {
		t.Error("ResolveBox(nonexistent) should error")
	}
	if _, err := ResolveBox(cfg, "off", "test", "", ResolveOpts{}); err == nil {
		t.Error("ResolveBox(off) should error (disabled)")
	}
	if _, err := ResolveBox(cfg, "off", "test", "", ResolveOpts{IncludeDisabled: true}); err != nil {
		t.Errorf("ResolveBox(off, IncludeDisabled=true) should succeed, got: %v", err)
	}
}

func TestResolveBox_NamespaceDelegation(t *testing.T) {
	sub := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"widget": {From: "fedora-image", Require: []spec.CandyRef{}},
		}),
		PluginKinds: fedoraKinds(),
	}
	root := &spec.Config{
		Namespaces: map[string]*spec.Config{"sub": sub},
	}
	resolved, err := ResolveBox(root, "sub.widget", "test", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox(sub.widget) error = %v", err)
	}
	if resolved.Name != "widget" {
		t.Errorf("Name = %q, want widget (leaf, resolved in namespace context)", resolved.Name)
	}
}

func TestResolveAllBox_DisabledExcludedAndRequestedNamespacedTarget(t *testing.T) {
	disabled := false
	sub := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"widget": {From: "fedora-image", Require: []spec.CandyRef{}},
		}),
		PluginKinds: fedoraKinds(),
	}
	root := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"app": {From: "fedora-image", Require: []spec.CandyRef{}},
			"off": {From: "fedora-image", Enabled: &disabled, Require: []spec.CandyRef{}},
		}),
		PluginKinds: fedoraKinds(),
		Namespaces:  map[string]*spec.Config{"sub": sub},
	}

	all, err := ResolveAllBox(root, "test", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveAllBox() error = %v", err)
	}
	if _, ok := all["app"]; !ok {
		t.Error("app missing from resolved set")
	}
	if _, ok := all["off"]; ok {
		t.Error("disabled box 'off' should be excluded by default")
	}
	if _, ok := all["sub.widget"]; ok {
		t.Error("sub.widget should NOT be pulled without an explicit request (unreachable base)")
	}

	withReq, err := ResolveAllBox(root, "test", "", ResolveOpts{RequestedBoxes: []string{"sub.widget"}})
	if err != nil {
		t.Fatalf("ResolveAllBox(RequestedBoxes) error = %v", err)
	}
	if _, ok := withReq["sub.widget"]; !ok {
		t.Error("sub.widget should be pulled when explicitly requested")
	}
}
