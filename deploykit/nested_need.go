package deploykit

// nested_need.go — D-NEST-7's tree-position derivation: a node written inside a `pod` or `vm`
// adds the `host` of its kind's row to its parent's needs, and only there. The dotted key IS the
// tree position (D-NEST-4), so one walk over the resolved deploy map finds every parent and
// unions the child kind's row into it — never an authored capability, never a special case.
//
// Both halves are the STAMPED declared traits (D-LAW-8, D-GEN-5): the row is what the child
// kind's substrate declared as `#DeployTraits.host` (stamped onto node.Descent by
// DescentFromTraits), and the nesting position is the parent's declared venue — the container
// venue (pod) or the exclusive ssh machine venue (vm). The derivation never consults a
// substrate kind word.

import (
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
)

// DeriveNestedParentNeeds unions each nested node's derived host row into its parent
// deployment's resolved need (D-NEST-7, D-HW-1). It mutates the deploy map's parent entries in
// place; the caller runs it once, after the resolved project's deploy tree is built and stamped,
// and before the envelope is exported.
func DeriveNestedParentNeeds(deploy map[string]spec.Deploy) {
	keys := make([]string, 0, len(deploy))
	for key := range deploy {
		keys = append(keys, key)
	}
	sort.Strings(keys) // deterministic: the union is commutative, the ORDER is what a diff sees
	for _, key := range keys {
		child := deploy[key]
		parentKey := parentDeployKey(deploy, key)
		if parentKey == "" {
			continue
		}
		if child.Descent == nil || child.Descent.Host == nil {
			// The kind's row is its declared trait; a kind that declares none (local, agent,
			// volume) contributes nothing from tree position.
			continue
		}
		parent := deploy[parentKey]
		if !nestingHostVenue(parent.Descent) {
			// D-NEST-7's row is what a node adds INSIDE a pod or vm; the venue's declared
			// traits place the parent there, so the check reads the stamp, never the word.
			continue
		}
		parent.Need = unionNeed(parent.Need, *child.Descent.Host)
		deploy[parentKey] = parent
	}
}

// parentDeployKey returns the nearest ancestor key of key: the longest dotted prefix present in
// the deploy map (D-NEST-4's dotted identity is the tree position, D-NEST-1).
func parentDeployKey(deploy map[string]spec.Deploy, key string) string {
	for p := key; strings.Contains(p, "."); {
		p = p[:strings.LastIndex(p, ".")]
		if _, ok := deploy[p]; ok {
			return p
		}
	}
	return ""
}

// nestingHostVenue reports whether a node's stamped traits place it at D-NEST-7's nesting
// position: the container venue (pod) or the exclusive ssh machine venue (vm). The traits are
// the substrate's DECLARED #DeployTraits, projected onto node.Descent by DescentFromTraits; the
// substrate kind word is never consulted. A kubevirt node (its own venue) and a microvm backend
// (ssh, but not the exclusive machine venue) are not the table's parents.
func nestingHostVenue(d *spec.DescentDescriptor) bool {
	return d != nil && (d.Venue == "container" || (d.Venue == "ssh" && d.ExclusiveVenue))
}
