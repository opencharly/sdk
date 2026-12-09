package loaderkit

// nested_need_test.go — the RESOLVE WIRING D-NEST-7 owns. The deploy tree (dotted keys, D-NEST-4)
// is carried by the unified file; ProjectResolvedProject must project it with each nested node's
// DECLARED host trait unioned into its parent's resolved Need. Both halves are stamped traits:
// the child's row is node.Descent.Host, the nesting position is the parent's declared venue. The
// controls fail on a derivation that selects either one by a substrate kind word.

import (
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// deviceNeed mirrors the generated Need.Device value type: the CUE #Need embeds #LeaseFields at
// the embedding site, so the generator emits an ANONYMOUS struct and this alias is type-identical.
type deviceNeed = struct {
	Exclusive bool `yaml:"exclusive,omitempty" json:"exclusive"`
}

func engineHostRow() *spec.Need {
	return &spec.Need{
		Device:    map[string]deviceNeed{"fuse": {}, "tun": {}},
		Isolation: map[string]struct{}{"userns": {}},
	}
}

func hypervisorHostRow() *spec.Need {
	return &spec.Need{Device: map[string]deviceNeed{"kvm": {}, "vhost_net": {}}}
}

// substrateTraits is the DECLARED per-word trait data the substrate plugin advertises and the
// loader threads into the stamp (the same shape spec.Threaded.DeployTraits carries).
func substrateTraits() map[string]*spec.DeployTraits {
	return map[string]*spec.DeployTraits{
		"pod":   {Venue: "container", ImageBacked: true, ImageContext: true, Host: engineHostRow()},
		"vm":    {Venue: "ssh", MachineVenue: true, ExclusiveVenue: true, Host: hypervisorHostRow()},
		"local": {Venue: "shell", MachineVenue: true},
		// A microvm backend: an ssh venue that is NOT the exclusive machine venue, so it is
		// not one of D-NEST-7's parents.
		"firecracker": {Venue: "ssh", ImageBacked: true, Host: hypervisorHostRow()},
	}
}

func TestProjectResolvedProject_DerivesNestedParentNeeds(t *testing.T) {
	uf := &spec.UnifiedFile{Deploy: map[string]spec.Deploy{
		"sandbox":        {Target: "pod"},
		"sandbox.guest":  {Target: "vm"},
		"sandbox.nested": {Target: "pod"},
		"plain":          {Target: "pod"},
		"plain.shell":    {Target: "local"},
		// "traitonly" carries a child whose WORD is pod but whose DECLARED row is the
		// hypervisor one: the derivation must follow the trait, never the word.
		"traitonly":          {Target: "pod"},
		"traitonly.declared": {Target: "pod"},
		// "wordonly" carries a child whose WORD is vm but that declares no row at all: the
		// derivation must contribute nothing (there is no Go table to fall back to).
		"wordonly":      {Target: "vm"},
		"wordonly.mute": {Target: "vm"},
		// "microhost" is an ssh venue that is not the exclusive machine venue: D-NEST-7's
		// parents are the container venue (pod) and the exclusive ssh venue (vm), so the
		// child's row is not added.
		"microhost":       {Target: "firecracker"},
		"microhost.guest": {Target: "vm"},
	}}
	traits := substrateTraits()
	threaded := spec.Threaded{DeployTraits: traits}
	StampDeployDescents(uf, threaded)
	// The two controls that make the WORD useless: overwrite the stamped descents.
	declared := uf.Deploy["traitonly.declared"]
	declared.Descent = spec.DescentFromTraits(&spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true, Host: hypervisorHostRow()})
	uf.Deploy["traitonly.declared"] = declared
	mute := uf.Deploy["wordonly.mute"]
	mute.Descent = spec.DescentFromTraits(&spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true})
	uf.Deploy["wordonly.mute"] = mute

	rp, err := ProjectResolvedProject(&spec.Config{}, nil, uf, &buildkit.DistroConfig{}, &buildkit.BuilderConfig{}, nil, t.TempDir(), "2026.1.1", "2026.1.1", projectTestSeams(), nil, nil)
	if err != nil {
		t.Fatalf("ProjectResolvedProject: %v", err)
	}

	parent := rp.Deploy["sandbox"]
	if parent == nil {
		t.Fatalf("rp.Deploy lost the sandbox entry: %v", rp.Deploy)
	}
	for _, want := range []string{"kvm", "vhost_net", "fuse", "tun"} {
		if _, ok := parent.Need.Device[want]; !ok {
			t.Errorf("sandbox.Need.Device lacks %q, want it derived from the nested nodes: %+v", want, parent.Need.Device)
		}
	}
	if _, ok := parent.Need.Isolation["userns"]; !ok {
		t.Errorf("sandbox.Need.Isolation lacks userns, want it derived from the nested pod: %+v", parent.Need.Isolation)
	}
	plain := rp.Deploy["plain"]
	if plain == nil || len(plain.Need.Device) != 0 {
		t.Errorf("plain.Need.Device = %+v, want nothing (a local child adds nothing)", plain.Need.Device)
	}

	// The DECLARED row decides, not the word: this pod-worded child declared the hypervisor
	// row, so the parent gains kvm/vhost_net and never fuse/tun.
	traitOnly := rp.Deploy["traitonly"]
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := traitOnly.Need.Device[want]; !ok {
			t.Errorf("traitonly.Need.Device lacks %q, want the child's DECLARED row: %+v", want, traitOnly.Need.Device)
		}
	}
	for _, unwanted := range []string{"fuse", "tun"} {
		if _, ok := traitOnly.Need.Device[unwanted]; ok {
			t.Errorf("traitonly.Need.Device has %q, the POD word's row — the derivation followed the word, not the declared trait: %+v", unwanted, traitOnly.Need.Device)
		}
	}

	// A vm-worded child that declares NO row contributes nothing: no Go table stands in.
	wordOnly := rp.Deploy["wordonly"]
	if wordOnly == nil || len(wordOnly.Need.Device) != 0 {
		t.Errorf("wordonly.Need.Device = %+v, want nothing (the child declares no host row)", wordOnly.Need.Device)
	}

	// An ssh venue that is not the exclusive machine venue is not one of D-NEST-7's parents.
	micro := rp.Deploy["microhost"]
	if micro == nil || len(micro.Need.Device) != 0 {
		t.Errorf("microhost.Need.Device = %+v, want nothing (not the exclusive machine venue)", micro.Need.Device)
	}

	if child := rp.Deploy["sandbox.guest"]; child == nil || len(child.Need.Device) != 0 {
		t.Errorf("the child's own Need was mutated: %+v", child.Need.Device)
	}
}
