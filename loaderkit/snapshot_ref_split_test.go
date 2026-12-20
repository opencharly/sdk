package loaderkit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestSplitVMSnapshotRef — the unified from: name:tag spelling splits on the LAST ':':
// a VM entity name may not contain ':', so the split is unambiguous; no ':' → plain name.
func TestSplitVMSnapshotRef(t *testing.T) {
	cases := []struct{ ref, name, snap string }{
		{"base:golden", "base", "golden"},
		{"base", "base", ""},
		{"a:b:c", "a:b", "c"}, // last-colon split: the entity is a:b, the snapshot c
	}
	for _, c := range cases {
		name, snap := splitVMSnapshotRef(c.ref)
		if name != c.name || snap != c.snap {
			t.Errorf("splitVMSnapshotRef(%q) = (%q, %q), want (%q, %q)", c.ref, name, snap, c.name, c.snap)
		}
	}
}

// TestSetDeployCrossRefSplitsVMSnapshot — the scalar deploy form: a vm deploy's cross-ref
// base:golden splits into From+FromSnapshot; a pod's `from:` (an image-backed
// substrate) is its box, source or source pod and is NEVER split into the snapshot fields.
func TestSetDeployCrossRefSplitsVMSnapshot(t *testing.T) {
	threaded := spec.Threaded{
		DeployTraits: map[string]*spec.DeployTraits{
			"vm":  {Venue: "ssh"},
			"pod": {Venue: "container", ImageBacked: true},
		},
	}
	// vm: base:golden → From=base, FromSnapshot=golden
	var vm spec.DeployNode
	SetDeployCrossRef(&vm, "vm", "base:golden", threaded)
	if vm.From != "base" || vm.FromSnapshot != "golden" {
		t.Errorf("vm cross-ref: got From=%q FromSnapshot=%q, want base/golden", vm.From, vm.FromSnapshot)
	}
	// vm: base (no tag) → From=base, FromSnapshot=""
	vm = spec.DeployNode{}
	SetDeployCrossRef(&vm, "vm", "base", threaded)
	if vm.From != "base" || vm.FromSnapshot != "" {
		t.Errorf("vm plain ref: got From=%q FromSnapshot=%q, want base/empty", vm.From, vm.FromSnapshot)
	}
	// pod: web → From names the box, source or pod (D-DEP-9); never an Image, never a snapshot
	var pod spec.DeployNode
	SetDeployCrossRef(&pod, "pod", "web", threaded)
	if pod.From != "web" || pod.Image != "" || pod.FromSnapshot != "" {
		t.Errorf("pod cross-ref: got From=%q Image=%q FromSnapshot=%q, want From=web alone", pod.From, pod.Image, pod.FromSnapshot)
	}
}
