package deploykit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// preempt_resolve_test.go — proves the helpers reproduce the preempt gathering
// behavior (gatherPreemptibleHolders/lookupVMClaimant/holderAddrFor/
// gpu-vendor projection) as pure functions of an already-materialized deploy tree.

func TestFindVMClaimant(t *testing.T) {
	tree := map[string]spec.DeployNode{
		"check-gpu-bed": {
			Target:            "vm",
			From:              "gpu-check-vm",
			Descent:           &spec.DescentDescriptor{Venue: "ssh"},
			RequiresExclusive: []string{"nvidia-gpu"},
		},
		"unrelated": {
			Target:  "pod",
			Descent: &spec.DescentDescriptor{Venue: ""},
		},
	}
	name, node, ok := FindVMClaimant(tree, "gpu-check-vm", "")
	if !ok {
		t.Fatal("expected a claimant match")
	}
	if name != "check-gpu-bed" {
		t.Errorf("name = %q, want check-gpu-bed", name)
	}
	if node.From != "gpu-check-vm" {
		t.Errorf("node.From = %q, want gpu-check-vm", node.From)
	}

	if _, _, ok := FindVMClaimant(tree, "no-such-entity", ""); ok {
		t.Error("expected no match for an unreferenced VM entity")
	}
}

func TestFindVMClaimant_RequiresSSHVenue(t *testing.T) {
	// A pod-target node with From+RequiresExclusive set (malformed authoring, or a non-vm
	// substrate reusing From) must NOT match — only an ssh-venue (vm) node is a valid claimant.
	tree := map[string]spec.DeployNode{
		"pod-imposter": {
			Target:            "pod",
			From:              "gpu-check-vm",
			Descent:           &spec.DescentDescriptor{Venue: ""},
			RequiresExclusive: []string{"nvidia-gpu"},
		},
	}
	if _, _, ok := FindVMClaimant(tree, "gpu-check-vm", ""); ok {
		t.Error("a non-ssh-venue node must never be treated as a VM claimant")
	}
}

func TestHolderAddrFor_DefaultsTargetToPod(t *testing.T) {
	addr := HolderAddrFor("myapp/staging", spec.DeployNode{})
	if addr.Target != "pod" {
		t.Errorf("Target = %q, want pod (empty target defaults to pod)", addr.Target)
	}
	if addr.Base != "myapp" || addr.Instance != "staging" {
		t.Errorf("Base/Instance = %q/%q, want myapp/staging", addr.Base, addr.Instance)
	}
	if addr.Vm != "" {
		t.Errorf("Vm = %q, want empty for a non-ssh-venue node", addr.Vm)
	}
}

// TestFindVMClaimant_IdentityScoped is the coverage for the claimantID argument the
// spec #135 fix added (FindVMClaimant gained a 3rd param: "scope the claim to the
// requesting deploy identity"). Many deploys routinely share one kind:vm entity and
// exactly one carries requires_exclusive — the entity-wide scan returned the FIRST
// match regardless of which sibling asked, so every VM created from that entity
// inherited the GPU claim (observed live: a GPU-free bed failed `charly vm create`
// demanding nvidia-gpu).
//
// Non-empty claimantID must resolve ONLY that exact deploy, compared after
// VmDomainIdentity normalization (deploy key with a slash and domain identity with
// a dash both match); a sibling with the same From but a different identity must
// NEVER be returned.
func TestFindVMClaimant_IdentityScoped(t *testing.T) {
	tree := map[string]spec.DeployNode{
		// the sibling that actually holds the GPU claim
		"vm/owned-bed": {
			Target:            "vm",
			From:              "gpu-check-vm",
			Descent:           &spec.DescentDescriptor{Venue: "ssh"},
			RequiresExclusive: []string{"nvidia-gpu"},
		},
		// a SIBLING from the same VM entity, NOT exclusive
		"vm/gpu-free-bed": {
			Target:  "vm",
			From:    "gpu-check-vm",
			Descent: &spec.DescentDescriptor{Venue: "ssh"},
		},
	}
	// the GPU-free sibling asks: it must NOT be handed the owned bed's claim.
	if name, _, ok := FindVMClaimant(tree, "gpu-check-vm", "gpu-free-bed"); ok {
		t.Errorf("a sibling must not inherit the claim: got %q", name)
	}
	// the owner asks: it gets its own claim, matched across the slash/dash identity forms.
	name, _, ok := FindVMClaimant(tree, "gpu-check-vm", "vm/owned-bed")
	if !ok || name != "vm/owned-bed" {
		t.Errorf("the owning deploy must resolve its own claim, got name=%q ok=%v", name, ok)
	}
}
