package deploykit

// project_deploy_nested_test.go — the derivation → merge → grant-input chain (D-NEST-7, D-CAP-6,
// D-HW-1): ProjectDeployConfig(uf) is the deployments section MergeDeployOntoMetadata reads, so a
// nested node's derived parent need must be there, and the merge must put it in meta.Need — the
// value the pod grant reads. The nested node is the loader's shape: an in-substrate Member of its
// owner; the row and the nesting position are the STAMPED declared traits.

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// deviceNeed mirrors the generated Need.Device value type (an anonymous struct the CUE embedding
// produces); the alias is type-identical.
type deviceNeed = struct {
	Exclusive bool `yaml:"exclusive,omitempty" json:"exclusive"`
}

func substrateTraitsFor(word string) *spec.DeployTraits {
	switch word {
	case "pod":
		return &spec.DeployTraits{Venue: "container", ImageBacked: true, ImageContext: true,
			Host: &spec.Need{Device: map[string]deviceNeed{"fuse": {}, "tun": {}}, Isolation: map[string]struct{}{"userns": {}}}}
	case "vm":
		return &spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true,
			Host: &spec.Need{Device: map[string]deviceNeed{"kvm": {}, "vhost_net": {}}}}
	case "local":
		return &spec.DeployTraits{Venue: "shell", MachineVenue: true}
	}
	return nil
}

func stampTraits(uf *spec.UnifiedFile) {
	for name, node := range uf.Deploy {
		n := node
		spec.StampDescent(&n, substrateTraitsFor)
		uf.Deploy[name] = n
	}
}

func TestProjectDeployConfigCarriesDerivedNeedsIntoTheGrant(t *testing.T) {
	uf := &spec.UnifiedFile{Deploy: map[string]spec.Deploy{
		"sandbox": {Target: "pod", Member: []spec.Member{
			{Name: "guest", Position: spec.PositionInSubstrate, Node: &spec.Deploy{Target: "vm"}},
		}},
		// The child's WORD is pod; its DECLARED row is the hypervisor one — the parent must
		// gain kvm/vhost_net and never fuse/tun, so a word-driven derivation fails here.
		"traitonly": {Target: "pod", Member: []spec.Member{
			{Name: "declared", Position: spec.PositionInSubstrate, Node: &spec.Deploy{Target: "pod"}},
		}},
	}}
	stampTraits(uf)
	declared := uf.Deploy["traitonly"]
	declared.Member[0].Node.Descent = spec.DescentFromTraits(substrateTraitsFor("vm"))
	uf.Deploy["traitonly"] = declared

	dc := ProjectDeployConfig(uf)
	if dc == nil {
		t.Fatal("ProjectDeployConfig returned nil for a project with deploys")
	}
	sandbox, ok := dc.Deploy["sandbox"]
	if !ok {
		t.Fatalf("dc.Deploy lost the sandbox entry: %v", dc.Deploy)
	}
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := sandbox.Need.Device[want]; !ok {
			t.Errorf("the per-host deploy entry lacks %q, want the D-NEST-7 derivation: %+v", want, sandbox.Need.Device)
		}
	}

	meta := spec.BoxMetadata{}
	MergeDeployOntoMetadata(&meta, dc, "sandbox", "")
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := meta.Need.Device[want]; !ok {
			t.Errorf("meta.Need (the grant input) lacks %q after the merge: %+v", want, meta.Need.Device)
		}
	}

	traitOnly := dc.Deploy["traitonly"]
	if _, ok := traitOnly.Need.Device["kvm"]; !ok {
		t.Errorf("traitonly lacks kvm, the child's DECLARED row: %+v", traitOnly.Need.Device)
	}
	for _, unwanted := range []string{"fuse", "tun"} {
		if _, ok := traitOnly.Need.Device[unwanted]; ok {
			t.Errorf("traitonly has %q, the POD word's row — the derivation followed the word: %+v", unwanted, traitOnly.Need.Device)
		}
	}
}
