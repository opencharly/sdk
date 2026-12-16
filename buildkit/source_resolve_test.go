package buildkit

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// source_resolve_test.go — the os of the source a box starts from fixes its cascade levels and
// build format (D-SRC-2), and its build_with: is inherited along the from: chain (D-IR-7).

// osFixtureKinds returns source and os nodes for the os tests: fedora-image names the os node
// fedora-43 (family fedora, version 43, dnf, inheriting fedora); fedora is the bare family node.
func osFixtureKinds(extra map[string]map[string]json.RawMessage) map[string]map[string]json.RawMessage {
	kinds := map[string]map[string]json.RawMessage{
		"source": {
			"fedora-image": json.RawMessage(`{"description":"Fedora 43 base image","oci":"registry.fedoraproject.org/fedora:43","os":"fedora-43"}`),
			"arch-image":   json.RawMessage(`{"description":"Arch base image","oci":"docker.io/library/archlinux:base","os":"arch"}`),
		},
		"os": {
			"fedora-43":  json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","inherit":["fedora"],"base_user":"user","init":{"container":"supervisord","system":"systemd"}}`),
			"arch":       json.RawMessage(`{"description":"Arch Linux","family":"arch","package_manager":"pacman","base_user":"arch","init":{"container":"supervisord","system":"systemd"}}`),
			"cachyos-os": json.RawMessage(`{"description":"CachyOS","family":"cachyos","package_manager":"pacman","inherit":["arch"],"init":{"container":"supervisord","system":"systemd"}}`),
		},
	}
	for k, v := range extra {
		kinds[k] = v
	}
	return kinds
}

// The cascade is the os node's own name, its family:version, its family, then every os its
// inherit: words name — most specific first; and its package manager fixes the build format.
func TestResolveBox_CascadeAndFormatFromTheSourcesOs(t *testing.T) {
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"app": {From: "fedora-image", Require: []spec.CandyRef{}, UserPolicy: "auto"},
		}),
		PluginKinds: osFixtureKinds(nil),
	}
	rb, err := ResolveBox(cfg, "app", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox: %v", err)
	}
	wantChain := []string{"fedora-43", "fedora:43", "fedora"}
	if len(rb.Distro) != len(wantChain) {
		t.Fatalf("Distro = %v, want %v", rb.Distro, wantChain)
	}
	for i, w := range wantChain {
		if rb.Distro[i] != w {
			t.Errorf("Distro[%d] = %q, want %q (chain %v)", i, rb.Distro[i], w, rb.Distro)
		}
	}
	if rb.Pkg != "rpm" || len(rb.BuildFormats) != 1 || rb.BuildFormats[0] != "rpm" {
		t.Errorf("Pkg/BuildFormats = %q / %v, want rpm (dnf)", rb.Pkg, rb.BuildFormats)
	}
	if rb.Base != "registry.fedoraproject.org/fedora:43" || !rb.IsExternalBase {
		t.Errorf("Base/IsExternalBase = %q / %v, want the source's oci image as an external base", rb.Base, rb.IsExternalBase)
	}
	if rb.User != "user" || !rb.UserAdopted {
		t.Errorf("User/UserAdopted = %q / %v, want base_user user adopted from the os node", rb.User, rb.UserAdopted)
	}
}

// A box starting from another box is built on that box's image; its cascade and format still
// come from the os of the source at the end of the chain.
func TestResolveBox_FromAnotherBoxKeepsTheChainAndTheOs(t *testing.T) {
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"base":  {From: "fedora-image", Require: []spec.CandyRef{}},
			"child": {From: "base", Require: []spec.CandyRef{}},
		}),
		PluginKinds: osFixtureKinds(nil),
	}
	rb, err := ResolveBox(cfg, "child", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox: %v", err)
	}
	if rb.Base != "base" || rb.IsExternalBase {
		t.Errorf("Base/IsExternalBase = %q / %v, want base as an internal base box", rb.Base, rb.IsExternalBase)
	}
	if rb.Pkg != "rpm" || len(rb.Distro) == 0 || rb.Distro[0] != "fedora-43" {
		t.Errorf("Pkg/Distro = %q / %v, want rpm and the chain from fedora-43", rb.Pkg, rb.Distro)
	}
}

// build_with: is the box's own map overlaid on its origin box's (D-IR-7); the build capabilities
// are the keys of the resolved map.
func TestResolveBox_BuildWithInheritsAlongTheFromChain(t *testing.T) {
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"base": {
				From:       "fedora-image",
				Build_with: map[string]spec.Ref{"pixi": "pixi-base", "npm": "npm-base"},
				Require:    []spec.CandyRef{},
			},
			"child": {
				From:       "base",
				Build_with: map[string]spec.Ref{"pixi": "pixi-child", "mise": "mise-child"},
				Require:    []spec.CandyRef{},
			},
		}),
		PluginKinds: osFixtureKinds(nil),
	}
	rb, err := ResolveBox(cfg, "child", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox: %v", err)
	}
	want := BuilderMap{"pixi": "pixi-child", "npm": "npm-base", "mise": "mise-child"}
	if len(rb.Builder) != len(want) {
		t.Fatalf("Builder = %v, want %v", rb.Builder, want)
	}
	for k, v := range want {
		if rb.Builder[k] != v {
			t.Errorf("Builder[%s] = %q, want %q", k, rb.Builder[k], v)
		}
	}
	if got := strings.Join(rb.BuilderCapabilities, ","); got != "mise,npm,pixi" {
		t.Errorf("BuilderCapabilities = %q, want mise,npm,pixi", got)
	}
}

// A bootstrap source names a builder node; the box starts from scratch with that builder.
func TestResolveBox_BootstrapSource(t *testing.T) {
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"root": {From: "arch-bootstrap", Require: []spec.CandyRef{}},
		}),
		PluginKinds: osFixtureKinds(map[string]map[string]json.RawMessage{
			"source": {"arch-bootstrap": json.RawMessage(`{"description":"Bootstrapped Arch rootfs","bootstrap":{"builder":"pacstrap","package":{"base":["base"]}},"os":"arch"}`)},
		}),
	}
	rb, err := ResolveBox(cfg, "root", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox: %v", err)
	}
	if rb.Base != "scratch" || rb.From != "builder:pacstrap" || rb.BootstrapBuilderImage != "pacstrap" || !rb.IsExternalBase {
		t.Errorf("Base/From/BootstrapBuilderImage/IsExternalBase = %q / %q / %q / %v, want scratch / builder:pacstrap / pacstrap / true",
			rb.Base, rb.From, rb.BootstrapBuilderImage, rb.IsExternalBase)
	}
	if rb.Pkg != "pac" {
		t.Errorf("Pkg = %q, want pac (pacman)", rb.Pkg)
	}
}

// A box starting from nothing, an unknown name, a disabled box, and a disk source fail loudly.
func TestResolveBox_RefusesBadStartingPoints(t *testing.T) {
	disabled := false
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"nothing":  {Require: []spec.CandyRef{}},
			"unknown":  {From: "no-such-node", Require: []spec.CandyRef{}},
			"disabled": {From: "off-box", Require: []spec.CandyRef{}},
			"off-box":  {From: "fedora-image", Enabled: &disabled, Require: []spec.CandyRef{}},
			"diskful":  {From: "disk-src", Require: []spec.CandyRef{}},
		}),
		PluginKinds: osFixtureKinds(map[string]map[string]json.RawMessage{
			"source": {"disk-src": json.RawMessage(`{"description":"Disk source","disk":{"url":"https://example.com/a.qcow2","sha256":"aa"},"os":"arch"}`)},
		}),
	}
	for _, c := range []struct{ box, wantErr string }{
		{"nothing", "from:"},
		{"unknown", "names neither a box nor a source"},
		{"disabled", "disabled box"},
		{"diskful", "disk or iso source"},
	} {
		if _, err := ResolveBox(cfg, c.box, "v1", "", ResolveOpts{}); err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("ResolveBox(%s) error = %v, want it to contain %q", c.box, err, c.wantErr)
		}
	}
}

// A data image starts from scratch and carries no cascade or format.
func TestResolveBox_DataImage(t *testing.T) {
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"data": {DataImage: true, Require: []spec.CandyRef{}},
		}),
	}
	rb, err := ResolveBox(cfg, "data", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox: %v", err)
	}
	if rb.Base != "scratch" || !rb.IsExternalBase || len(rb.BuildFormats) != 0 || len(rb.Distro) != 0 {
		t.Errorf("data image = Base %q external %v formats %v distro %v, want scratch, true, empty, empty",
			rb.Base, rb.IsExternalBase, rb.BuildFormats, rb.Distro)
	}
}

// An os node's inherit word is a vocabulary word (DESIGN §16.4), not a node reference: it gives
// its cascade level even when no os node of that name exists (fedora-43 inherits `fedora` with no
// fedora node), and inheriting a family whose node is absent is not an error.
func TestResolveBox_InheritWordNeedNotBeAnOsNode(t *testing.T) {
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"app": {From: "fedora-image", Require: []spec.CandyRef{}},
		}),
		PluginKinds: osFixtureKinds(nil),
	}
	rb, err := ResolveBox(cfg, "app", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox: %v", err)
	}
	want := []string{"fedora-43", "fedora:43", "fedora"}
	if len(rb.Distro) != len(want) {
		t.Fatalf("Distro = %v, want %v", rb.Distro, want)
	}
	for i := range want {
		if rb.Distro[i] != want[i] {
			t.Errorf("Distro[%d] = %q, want %q", i, rb.Distro[i], want[i])
		}
	}
}

// An os node whose inherit word names no os node still yields the word's own cascade level; an
// inherit word under a namespace that does not resolve adds its level too, with no error (the
// inherit word is vocabulary, not a reference the namespace table resolves).
func TestResolveBox_InheritWordAddsItsLevel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		inherit string
		want    []string
	}{
		{"no os node of the word", "arch", []string{"cachyos-os", "cachyos", "arch"}},
		{"unresolved namespace", "missing.arch", []string{"cachyos-os", "cachyos", "missing.arch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kinds := map[string]map[string]json.RawMessage{
				"source": {"cachyos-image": json.RawMessage(`{"description":"CachyOS image","oci":"docker.io/cachyos/cachyos-v3:latest","os":"cachyos-os"}`)},
				"os":     {"cachyos-os": json.RawMessage(`{"description":"CachyOS","family":"cachyos","package_manager":"pacman","inherit":["` + tc.inherit + `"],"init":{"container":"supervisord","system":"systemd"}}`)},
			}
			cfg := &spec.Config{
				Box:         boxMapOf(map[string]spec.BoxConfig{"cachy": {From: "cachyos-image", Require: []spec.CandyRef{}}}),
				PluginKinds: kinds,
			}
			rb, err := ResolveBox(cfg, "cachy", "v1", "", ResolveOpts{})
			if err != nil {
				t.Fatalf("ResolveBox: %v", err)
			}
			if len(rb.Distro) != len(tc.want) {
				t.Fatalf("Distro = %v, want %v", rb.Distro, tc.want)
			}
			for i := range tc.want {
				if rb.Distro[i] != tc.want[i] {
					t.Errorf("Distro[%d] = %q, want %q", i, rb.Distro[i], tc.want[i])
				}
			}
		})
	}
}
