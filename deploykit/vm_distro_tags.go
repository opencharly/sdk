package deploykit

import "github.com/opencharly/spec/spec"

// VmDistroTags is the distro tag chain of a VM whose source names distroKey, most specific first,
// with the package inheritance of that distro expanded (a cachyos guest also carries `arch`). It
// is the ONE derivation the VM deploy compiles a candy against and a VM check resolves a
// package_map against, so the name a check asks for is the name the deploy installed.
// nil for an empty key; an unknown distro is its key alone.
func VmDistroTags(distroKey string, distro map[string]*spec.ResolvedDistro) []string {
	if distroKey == "" {
		return nil
	}
	cfg := &spec.DistroConfig{Distro: distro}
	def := cfg.ResolveDistro([]string{distroKey})
	if def == nil {
		return []string{distroKey}
	}
	return cfg.ExpandPackageInheritance(spec.DistroTagChain(distroKey, def.Version))
}
