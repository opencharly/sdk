package loaderkit

import (
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// descent_stamp.go — the DATA-driven venue-hop descent stamp. It reads the registry-derived
// spec.Threaded.DeployTraits DATA snapshot for every deploy node's substrate word, so the stamp is
// registry-FREE and runs identically host-side or plugin-side (boundary law clause D: a kind-blind
// mechanism consults host-threaded DATA, never the registry). A word absent from the map resolves
// to the external-in-place default via spec.DescentFromTraits(nil).

// StampDeployDescents stamps every deploy node's venue-hop descent descriptor from the DeployTraits
// DATA snapshot. Idempotent.
//
// It recurses into EVERY imported NAMESPACE (nested `nsA.nsB`), not just the root map: a namespaced
// bed resolves from its OWNING namespace's UnifiedFile, so an unstamped namespace node reaches the
// run with Descent==nil — deploy.IsVmVenue then returns false and a `vm:` root is misclassified as a
// pod.
//
// The guard is NamespaceAncestors — the ONE path-scoped ancestor stack (namespace_walk.go) — so a
// mutual import (main↔sub) terminates while a shared namespace legitimately mounted at multiple
// alias paths is still stamped at each path.
func StampDeployDescents(uf *spec.UnifiedFile, t spec.Threaded) {
	stampDescents(uf, t, NamespaceAncestors{})
}

func stampDescents(uf *spec.UnifiedFile, t spec.Threaded, ancestors NamespaceAncestors) {
	leave, ok := ancestors.Enter(uf)
	if !ok {
		return
	}
	defer leave()
	traitsFor := func(word string) *spec.DeployTraits { return t.DeployTraits[word] }
	for name, node := range uf.Deploy {
		n := node
		kit.StampDescent(&n, traitsFor)
		uf.Deploy[name] = n
	}
	for _, sub := range uf.Namespaces {
		stampDescents(sub, t, ancestors)
	}
}
