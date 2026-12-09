package loaderkit

// nested_need_test.go — the RESOLVE WIRING D-NEST-7 owns. An authored inner node lives in its
// owner's Member list with Position in-substrate (the loader never puts it in the deploy map), so
// ProjectResolvedProject must walk that tree and union each nested node's DECLARED host trait into
// its parent's resolved Need. Both halves are stamped traits: the child's row is node.Descent.Host,
// the nesting position is the parent's declared venue. The controls fail on a derivation that
// selects either one by a substrate kind word, and on one that walks only the flat deploy map.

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

func nestedMember(name, position, target string) spec.Member {
	return spec.Member{Name: name, Position: position, Node: &spec.Deploy{Target: target}}
}

func TestProjectResolvedProject_DerivesNestedParentNeeds(t *testing.T) {
	uf := &spec.UnifiedFile{Deploy: map[string]spec.Deploy{
		// A pod whose body carries two inner nodes (a VM and a pod) and one alongside sibling.
		"sandbox": {Target: "pod", Member: []spec.Member{
			nestedMember("guest", spec.PositionInSubstrate, "vm"),
			nestedMember("nested", spec.PositionInSubstrate, "pod"),
			nestedMember("alongside", spec.PositionDeployLevel, "vm"),
		}},
		// A pod whose only inner node is a local: nothing to derive.
		"plain": {Target: "pod", Member: []spec.Member{
			nestedMember("shell", spec.PositionInSubstrate, "local"),
		}},
		// A pod whose inner node's WORD is pod but whose DECLARED row is the hypervisor one: the
		// derivation must follow the trait, never the word.
		"traitonly": {Target: "pod", Member: []spec.Member{
			nestedMember("declared", spec.PositionInSubstrate, "pod"),
		}},
		// A vm whose inner node's WORD is vm but that declares no row at all: nothing derived.
		"wordonly": {Target: "vm", Member: []spec.Member{
			nestedMember("mute", spec.PositionInSubstrate, "vm"),
		}},
		// An ssh venue that is not the exclusive machine venue is not one of D-NEST-7's parents.
		"microhost": {Target: "firecracker", Member: []spec.Member{
			nestedMember("guest", spec.PositionInSubstrate, "vm"),
		}},
		// Deeper nesting: a vm inside a pod, with a pod inside the vm.
		"deep": {Target: "pod", Member: []spec.Member{
			{Name: "vm", Position: spec.PositionInSubstrate, Node: &spec.Deploy{Target: "vm", Member: []spec.Member{
				nestedMember("inner", spec.PositionInSubstrate, "pod"),
			}}},
		}},
		// A deploy-level (beside) member is a sibling, not written inside the node.
		"beside": {Target: "pod", Member: []spec.Member{
			nestedMember("sibling", spec.PositionDeployLevel, "vm"),
		}},
	}}
	StampDeployDescents(uf, spec.Threaded{DeployTraits: substrateTraits()})
	// The two controls that make the WORD useless: overwrite the stamped descents.
	traitOnly := uf.Deploy["traitonly"]
	traitOnly.Member[0].Node.Descent = spec.DescentFromTraits(&spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true, Host: hypervisorHostRow()})
	uf.Deploy["traitonly"] = traitOnly
	wordOnly := uf.Deploy["wordonly"]
	wordOnly.Member[0].Node.Descent = spec.DescentFromTraits(&spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true})
	uf.Deploy["wordonly"] = wordOnly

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
	trait := rp.Deploy["traitonly"]
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := trait.Need.Device[want]; !ok {
			t.Errorf("traitonly.Need.Device lacks %q, want the child's DECLARED row: %+v", want, trait.Need.Device)
		}
	}
	for _, unwanted := range []string{"fuse", "tun"} {
		if _, ok := trait.Need.Device[unwanted]; ok {
			t.Errorf("traitonly.Need.Device has %q, the POD word's row — the derivation followed the word, not the declared trait: %+v", unwanted, trait.Need.Device)
		}
	}

	// A vm-worded child that declares NO row contributes nothing: no Go table stands in.
	word := rp.Deploy["wordonly"]
	if word == nil || len(word.Need.Device) != 0 {
		t.Errorf("wordonly.Need.Device = %+v, want nothing (the child declares no host row)", word.Need.Device)
	}

	// An ssh venue that is not the exclusive machine venue is not one of D-NEST-7's parents.
	micro := rp.Deploy["microhost"]
	if micro == nil || len(micro.Need.Device) != 0 {
		t.Errorf("microhost.Need.Device = %+v, want nothing (not the exclusive machine venue)", micro.Need.Device)
	}

	// Deeper nesting: the outer pod derives the vm's row; the vm derives the inner pod's.
	deep := rp.Deploy["deep"]
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := deep.Need.Device[want]; !ok {
			t.Errorf("deep.Need.Device lacks %q, want the nested vm's row: %+v", want, deep.Need.Device)
		}
	}
	inner := deep.Member[0].Node
	for _, want := range []string{"fuse", "tun"} {
		if _, ok := inner.Need.Device[want]; !ok {
			t.Errorf("the nested vm's Need.Device lacks %q, want the inner pod's row: %+v", want, inner.Need.Device)
		}
	}

	// A deploy-level (beside) member is a sibling, not written inside the node.
	beside := rp.Deploy["beside"]
	if beside == nil || len(beside.Need.Device) != 0 {
		t.Errorf("beside.Need.Device = %+v, want nothing (a deploy-level member is not inside the node)", beside.Need.Device)
	}
}
