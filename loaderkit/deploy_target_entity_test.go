package loaderkit

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestDeployTargetEntity gates the ONE deploy-hop chain resolver (Phase 3): a plain kind:vm
// entity passes through; a kind:check BED (the clone-base deploy) resolves its from: chain to
// the terminal template. Removing the Deploy hop fails the bed case.
func TestDeployTargetEntity(t *testing.T) {
	uf := &spec.UnifiedFile{
		Deploy: map[string]spec.DeployNode{
			"check-vm-clone-base": {From: "cachyos-vm"},
		},
		PluginKinds: map[string]map[string]json.RawMessage{
			"vm": {"cachyos-vm": json.RawMessage("{}")},
		},
	}
	if got, ok := DeployTargetEntity(uf, "cachyos-vm"); !ok || got != "cachyos-vm" {
		t.Fatalf("plain entity: got (%q, %v), want (cachyos-vm, true)", got, ok)
	}
	if got, ok := DeployTargetEntity(uf, "check-vm-clone-base"); !ok || got != "cachyos-vm" {
		t.Fatalf("deploy hop: got (%q, %v), want (cachyos-vm, true)", got, ok)
	}
	if _, ok := DeployTargetEntity(uf, "no-such"); ok {
		t.Fatal("an unknown name must not resolve")
	}
}

// TestDeployTargetEntityOtherKindIsNoVm pins that a stamped deployment of another kind never
// resolves to a VM entity, in the load and in an imported namespace: its `from:` names what that
// kind starts from, which may carry a VM entity's name.
func TestDeployTargetEntityOtherKindIsNoVm(t *testing.T) {
	for kind, traits := range map[string]*spec.DeployTraits{
		"pod":        {Venue: "container", ImageBacked: true, ImageContext: true},
		"local":      {Venue: "shell", MachineVenue: true},
		"kubernetes": {Venue: "shell", ImageContext: true, LeafOnly: true},
		"kubevirt":   {Venue: "kubevirt"},
		"external":   {},
	} {
		fold := func() *spec.UnifiedFile {
			return &spec.UnifiedFile{
				Deploy:      map[string]spec.DeployNode{"web": {From: "arch", Descent: spec.DescentFromTraits(traits)}},
				PluginKinds: map[string]map[string]json.RawMessage{"vm": {"arch": json.RawMessage("{}")}},
			}
		}
		uf := fold()
		uf.Namespaces = map[string]*spec.UnifiedFile{"ns": fold()}
		for _, name := range []string{"web", "ns.web"} {
			if got, ok := DeployTargetEntity(uf, name); ok {
				t.Errorf("%s: DeployTargetEntity(%s) = %q, want no VM entity", kind, name, got)
			}
		}
	}
}
