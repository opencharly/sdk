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
	"github.com/opencharly/sdk/internal/needtest"
	"github.com/opencharly/spec/spec"
)

func engineHostRow() spec.Need {
	return spec.Need{
		"device":    map[string]any{"fuse": map[string]any{}, "tun": map[string]any{}},
		"isolation": map[string]any{"userns": map[string]any{}},
	}
}

func hypervisorHostRow() spec.Need {
	return spec.Need{"device": map[string]any{"kvm": map[string]any{}, "vhost_net": map[string]any{}}}
}

// substrateTraits is the DECLARED per-word trait data the substrate plugin advertises and the
// loader threads into the stamp (the same shape spec.Threaded.DeployTraits carries).
func substrateTraits() map[string]*spec.DeployTraits {
	return map[string]*spec.DeployTraits{
		"pod":   {Venue: "container", ImageBacked: true, ImageContext: true, Host: engineHostRow()},
		"vm":    {Venue: "ssh", MachineVenue: true, ExclusiveVenue: true, Host: hypervisorHostRow()},
		"local": {Venue: "shell", MachineVenue: true},
		// An ssh venue that is NOT the exclusive machine venue, so it is
		// not one of D-NEST-7's parents.
		"sshguest": {Venue: "ssh", ImageBacked: true, Host: hypervisorHostRow()},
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
		"sshhost": {Target: "sshguest", Member: []spec.Member{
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
		if _, ok := needtest.Entries(t, parent.Need, "device")[want]; !ok {
			t.Errorf("sandbox.Need: device lacks %q, want it derived from the nested nodes: %+v", want, needtest.Entries(t, parent.Need, "device"))
		}
	}
	if _, ok := needtest.Entries(t, parent.Need, "isolation")["userns"]; !ok {
		t.Errorf("sandbox.Need.Isolation lacks userns, want it derived from the nested pod: %+v", needtest.Entries(t, parent.Need, "isolation"))
	}
	plain := rp.Deploy["plain"]
	if plain == nil || len(needtest.Entries(t, plain.Need, "device")) != 0 {
		t.Errorf("plain.Need: device = %+v, want nothing (a local child adds nothing)", needtest.Entries(t, plain.Need, "device"))
	}

	// The DECLARED row decides, not the word: this pod-worded child declared the hypervisor
	// row, so the parent gains kvm/vhost_net and never fuse/tun.
	trait := rp.Deploy["traitonly"]
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := needtest.Entries(t, trait.Need, "device")[want]; !ok {
			t.Errorf("traitonly.Need: device lacks %q, want the child's DECLARED row: %+v", want, needtest.Entries(t, trait.Need, "device"))
		}
	}
	for _, unwanted := range []string{"fuse", "tun"} {
		if _, ok := needtest.Entries(t, trait.Need, "device")[unwanted]; ok {
			t.Errorf("traitonly.Need: device has %q, the POD word's row — the derivation followed the word, not the declared trait: %+v", unwanted, needtest.Entries(t, trait.Need, "device"))
		}
	}

	// A vm-worded child that declares NO row contributes nothing: no Go table stands in.
	word := rp.Deploy["wordonly"]
	if word == nil || len(needtest.Entries(t, word.Need, "device")) != 0 {
		t.Errorf("wordonly.Need: device = %+v, want nothing (the child declares no host row)", needtest.Entries(t, word.Need, "device"))
	}

	// An ssh venue that is not the exclusive machine venue is not one of D-NEST-7's parents.
	other := rp.Deploy["sshhost"]
	if other == nil || len(needtest.Entries(t, other.Need, "device")) != 0 {
		t.Errorf("sshhost.Need: device = %+v, want nothing (not the exclusive machine venue)", needtest.Entries(t, other.Need, "device"))
	}

	// Deeper nesting: the outer pod derives the vm's row; the vm derives the inner pod's.
	deep := rp.Deploy["deep"]
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := needtest.Entries(t, deep.Need, "device")[want]; !ok {
			t.Errorf("deep.Need: device lacks %q, want the nested vm's row: %+v", want, needtest.Entries(t, deep.Need, "device"))
		}
	}
	inner := deep.Member[0].Node
	for _, want := range []string{"fuse", "tun"} {
		if _, ok := needtest.Entries(t, inner.Need, "device")[want]; !ok {
			t.Errorf("the nested vm's Need: device lacks %q, want the inner pod's row: %+v", want, needtest.Entries(t, inner.Need, "device"))
		}
	}

	// A deploy-level (beside) member is a sibling, not written inside the node.
	beside := rp.Deploy["beside"]
	if beside == nil || len(needtest.Entries(t, beside.Need, "device")) != 0 {
		t.Errorf("beside.Need: device = %+v, want nothing (a deploy-level member is not inside the node)", needtest.Entries(t, beside.Need, "device"))
	}
}
