package sdk

import (
	"runtime/debug"
)

// PluginVersion is the release identity of the plugin binary containing this package. The
// BUILDER sets it from the ref it resolved, with
//
//	-ldflags "-X github.com/opencharly/sdk.PluginVersion=<ref>"
//
// (charly's host build and the image bake both know the ref before they compile). It is empty
// in a plain `go build`; the derivation in version() then consults the plugin's named module
// (FromModule) and, failing that, answers "(devel)".
var PluginVersion string

// moduleVersion returns the build-info version recorded for path as a DEPENDENCY — the case a
// plugin compiled into the host hits (its module is one of the host binary's go.mod deps) — or
// "" when the binary records none.
func moduleVersion(path string) string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range bi.Deps {
		if dep.Path == path {
			if dep.Replace != nil {
				return dep.Replace.Version
			}
			return dep.Version
		}
	}
	return ""
}

// version resolves the plugin's release identity for one meta server. It is DERIVED, never a
// hand-kept literal:
//
//  1. PluginVersion, when the builder injected it (the default external placement);
//  2. moduleVersion(modulePath), when the plugin passes its own module path through FromModule —
//     a plugin compiled INTO the host: its go.mod version is in the host binary's build info;
//  3. "(devel)" — an honest answer for a build that records no version. A standalone plugin built
//     by the host records "(devel)" as its main module version (measured: `go version -m` on a
//     tagged plugin built the way the host builds it), so there is no main-module fallback to
//     consult — the builder injects PluginVersion for that placement.
func version(modulePath string) string {
	if PluginVersion != "" {
		return PluginVersion
	}
	if modulePath != "" {
		if v := moduleVersion(modulePath); v != "" && v != "(devel)" {
			return v
		}
	}
	return "(devel)"
}
