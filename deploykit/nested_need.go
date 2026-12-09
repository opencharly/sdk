package deploykit

// nested_need.go — D-NEST-7's tree-position derivation: a node written inside a `pod` or `vm`
// adds the `host` of its kind's row to its parent's needs, and only there. The dotted key IS the
// tree position (D-NEST-4), so one walk over the resolved deploy map finds every parent and
// unions the child kind's row into it — never an authored capability, never a special case.

import (
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
)

// DeriveNestedParentNeeds unions each nested node's derived host row into its parent
// deployment's resolved need (D-NEST-7, D-HW-1). It mutates the deploy map's parent entries in
// place; the caller runs it once, after the resolved project's deploy tree is built and before
// the envelope is exported.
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
		parent := deploy[parentKey]
		if parent.Target != "pod" && parent.Target != "vm" {
			// D-NEST-7's table is the host row a node adds INSIDE a pod or vm; any other
			// parent grants nothing from tree position.
			continue
		}
		row := nestedHostNeed(child.Target)
		if row == nil {
			continue
		}
		parent.Need = unionNeed(parent.Need, *row)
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

// nestedHostNeed is the D-NEST-7 table verbatim: the host row of a kind written inside a pod or
// vm — a container engine needs fuse and tun plus user-namespace sandboxes; a hypervisor needs
// kvm and vhost_net. local, agent and volume add nothing.
//
// The map value types are reconstructed because spec generates Need.Device/Need.Isolation as
// ANONYMOUS structs: the CUE `#Need` embeds `#LeaseFields` at the embedding site, so the generator
// has no named element type to emit (checked: spec's spec package defines no DeviceNeed/Isolation
// entry type). The struct here matches the generated field EXACTLY (fields and tags), so the
// assignment is type-identical; a drift would fail the build.
func nestedHostNeed(kind string) *spec.Need {
	switch kind {
	case "pod", "kubernetes":
		return &spec.Need{
			Device: map[string]struct {
				Exclusive bool `yaml:"exclusive,omitempty" json:"exclusive"`
			}{"fuse": {}, "tun": {}},
			Isolation: map[string]struct{}{"userns": {}},
		}
	case "vm":
		return &spec.Need{
			Device: map[string]struct {
				Exclusive bool `yaml:"exclusive,omitempty" json:"exclusive"`
			}{"kvm": {}, "vhost_net": {}},
		}
	}
	return nil
}
