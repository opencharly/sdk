package deploykit

import (
	"fmt"
	"slices"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// dev_packaging.go — the check instance's build under test (D-CHK-4). charly's own packaging is
// one node, charly-packaging, in the opencharly/charly repository and released with the charly it
// packages (D-CANDY-11). A check instance's compile widens its envelope with that node at the
// running charly's release (DevPackagingRef), finds it there (DevPackagingNode), and installs every
// package a candy names that the node builds from the running binary instead of the repository's
// copy (bedPackage). A dev build of charly serves the repository from the checkout it was built
// from, so the node is the one of the source under test, never a published one.

// devPackagingSource is the location of the charly-packaging node (D-CANDY-11).
const devPackagingSource = "@github.com/opencharly/charly/packaging"

// DevPackagingRef names the charly-packaging node of the running charly's release as an extra
// candy ref. It belongs to no box, so its scope is empty (an independent composition).
func DevPackagingRef() (spec.ExtraCandyRef, error) {
	_, version, err := kit.ActiveCharly()
	if err != nil {
		return spec.ExtraCandyRef{}, fmt.Errorf("check instance: the running charly's release: %w", err)
	}
	return spec.ExtraCandyRef{Ref: devPackagingSource + ":v" + version}, nil
}

// CheckInstanceRefs is the extra candy refs a compile or build scans with: refs, and for a check
// instance (devLocalPkg) the charly-packaging node of the running charly's release
// (DevPackagingRef). The one widening every check-instance scan applies — the deploy compile's
// envelope and the image build's resolve alike.
func CheckInstanceRefs(refs []spec.ExtraCandyRef, devLocalPkg bool) ([]spec.ExtraCandyRef, error) {
	if !devLocalPkg {
		return refs, nil
	}
	ref, err := DevPackagingRef()
	if err != nil {
		return nil, err
	}
	return append(slices.Clone(refs), ref), nil
}

// DevPackagingNode returns the charly-packaging node of the running charly's release from a
// check instance's envelope: the candy the envelope holds under DevPackagingRef's key, which must
// declare `packaging` (D-CANDY-11). It is found by that ref, never by scanning for a packaging
// section — an older release of another repository may still carry one.
func DevPackagingNode(candies map[string]CandyModel) (CandyModel, error) {
	key := spec.BareCandyRef(devPackagingSource)
	node := candies[key]
	if node == nil {
		return nil, fmt.Errorf("check instance: the project holds no %s (the charly-packaging node, D-CANDY-11)", key)
	}
	if node.Packaging() == nil {
		return nil, fmt.Errorf("check instance: %s (%s) declares no packaging (D-CANDY-11)", key, node.GetName())
	}
	return node, nil
}

// bedPackage returns the package among the candy's packages for img that the packaging node
// builds, and the variant that builds it; "" when node is nil (no check instance), when img's
// distro declares no localpkg-capable format to install a built package with, or when the candy
// installs none of the node's packages.
func bedPackage(layer CandyModel, img *ResolvedBox, node spec.CandyReader) (name, variant string) {
	if node == nil || img.DistroDef == nil {
		return "", ""
	}
	if _, lp := img.DistroDef.LocalPkgFormat(img.Pkg); lp == nil {
		return "", ""
	}
	pkg := node.Packaging()
	pkgs, _, _ := ResolveCascadePackages(layer, img)
	for _, p := range pkgs {
		bare := buildkit.PkgName(p)
		if v, ok := pkg.VariantOf(bare); ok {
			return bare, v
		}
	}
	return "", ""
}
