package deploykit

// nested_need.go — D-NEST-7's tree-position derivation: a node written inside a `pod` or `vm`
// adds the `host` of its kind's row to its parent's needs, and only there. The loader keeps an
// authored inner node in its owner's Member list with Position in-substrate (the position IS the
// declaration, D-NEST-2/D-NEST-7), so one recursion over each deploy's member tree finds every
// parent and unions the child kind's row into it — never an authored capability, never a special
// case.
//
// Both halves are the STAMPED declared traits (D-LAW-8, D-GEN-5): the row is what the child
// kind's substrate declared as `#DeployTraits.host` (stamped onto node.Descent by
// DescentFromTraits), and the nesting position is the parent's declared venue — the container
// venue (pod) or the exclusive ssh machine venue (vm). The derivation never consults a substrate
// kind word.

import (
	"sort"

	"github.com/opencharly/spec/spec"
)

// DeriveNestedParentNeeds unions each nested node's derived host row into its parent
// deployment's resolved need (D-NEST-7, D-HW-1). It walks every deploy's member tree, mutating
// the parent entries in place; the caller runs it once, after the tree is built and stamped, and
// before the envelope is exported.
func DeriveNestedParentNeeds(deploy map[string]spec.Deploy) {
	keys := make([]string, 0, len(deploy))
	for key := range deploy {
		keys = append(keys, key)
	}
	sort.Strings(keys) // deterministic: the union is commutative, the ORDER is what a diff sees
	for _, key := range keys {
		node := deploy[key]
		deriveMemberNeeds(&node)
		deploy[key] = node
	}
}

// deriveMemberNeeds unions each in-substrate member's declared host row into the node's need and
// recurses into that member for deeper nesting (a pod written inside a vm written inside a pod:
// the outer pod derives the vm's row, the vm derives the inner pod's). A deploy-level member is a
// sibling of the kind key, not written inside the node, so it adds nothing.
func deriveMemberNeeds(parent *spec.Deploy) {
	for i := range parent.Member {
		m := &parent.Member[i]
		if m.Node == nil {
			continue
		}
		if m.Position == spec.PositionInSubstrate && nestingHostVenue(parent.Descent) {
			if m.Node.Descent != nil && m.Node.Descent.Host != nil {
				parent.Need = unionNeed(parent.Need, *m.Node.Descent.Host)
			}
		}
		deriveMemberNeeds(m.Node)
	}
}

// nestingHostVenue reports whether a node's stamped traits place it at D-NEST-7's nesting
// position: the container venue (pod) or the exclusive ssh machine venue (vm). The traits are
// the substrate's DECLARED #DeployTraits, projected onto node.Descent by DescentFromTraits; the
// substrate kind word is never consulted. A kubevirt node (its own venue) and a microvm backend
// (ssh, but not the exclusive machine venue) are not the table's parents.
func nestingHostVenue(d *spec.DescentDescriptor) bool {
	return d != nil && (d.Venue == "container" || (d.Venue == "ssh" && d.ExclusiveVenue))
}
