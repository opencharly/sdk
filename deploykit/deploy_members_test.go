package deploykit

// The deploy.IsVmVenue/deploy.IsContainerVenue predicates read ONLY the wire-stamped node.Descent, and every node
// a member comes from a loaded, Descent-stamped project, so the fixtures here stamp Descent.

import (
	"testing"

	"github.com/opencharly/spec/deploy"
	"github.com/opencharly/spec/spec"
)

func vmNode(from string) *spec.DeployNode {
	// A host-libvirt vm: the ssh venue AND the ExclusiveVenue host-lease trait (the
	// traits table declares both for vm). A kubevirt node carries its OWN `kubevirt`
	// venue (same ssh TRANSPORT, no ExclusiveVenue) and is deliberately NOT a libvirt
	// member. Stamped through the REAL derivation (spec.DescentFromTraits) so the
	// descriptor carries the DERIVED Transport the venue predicates read (SshVenue reads
	// transport, not the venue token), exactly as the loader's StampDescent produces it —
	// a hand-built DescentDescriptor carrying only Venue would omit Transport and
	// misclassify the node.
	return &spec.DeployNode{From: from, Descent: spec.DescentFromTraits(&spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true, BedTarget: true})}
}

// kubevirtNode models the OTHER ssh-TRANSPORT substrate: kubevirt (its own `kubevirt`
// venue, no ExclusiveVenue).
func kubevirtNode() *spec.DeployNode {
	return &spec.DeployNode{Descent: spec.DescentFromTraits(&spec.DeployTraits{Venue: "kubevirt", ImageBacked: true, BedTarget: true})}
}

func podNode() *spec.DeployNode {
	return &spec.DeployNode{Descent: spec.DescentFromTraits(&spec.DeployTraits{Venue: "container"})}
}

func localNode() *spec.DeployNode {
	return &spec.DeployNode{Descent: spec.DescentFromTraits(&spec.DeployTraits{Venue: "shell"})}
}

// TestIsVmVenue_IsContainerVenue covers the routing predicates over Descent-stamped
// fixtures (the shape every node of a loaded project carries).
func TestIsVmVenue_IsContainerVenue(t *testing.T) {
	if !deploy.IsContainerVenue(podNode()) {
		t.Errorf("a container-venue node should be a pod member")
	}
	if deploy.IsContainerVenue(vmNode("x")) || deploy.IsContainerVenue(localNode()) {
		t.Errorf("vm/local venue nodes should NOT be container members")
	}
	if !deploy.IsVmVenue(vmNode("x")) {
		t.Errorf("an ssh-venue node WITH the ExclusiveVenue trait should be a vm member")
	}
	if deploy.IsVmVenue(kubevirtNode()) {
		t.Errorf("a kubevirt node (its own kubevirt venue, NO ExclusiveVenue) must NOT be a vm member")
	}
	if deploy.IsVmVenue(podNode()) || deploy.IsVmVenue(localNode()) {
		t.Errorf("container/local venue nodes should NOT be vm members")
	}
	if deploy.IsContainerVenue(nil) || deploy.IsVmVenue(nil) {
		t.Errorf("a nil node is neither venue")
	}
}
