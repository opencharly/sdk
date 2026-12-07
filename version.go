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
// in a plain `go build`; the derivation in version() then falls back to the module build info.
var PluginVersion string

// moduleVersion returns the build-info version recorded for path — a dependency's go.mod
// version, the main module's own, or "" when the binary records none for it.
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
	if bi.Main.Path == path {
		return bi.Main.Version
	}
	return ""
}

// version resolves the plugin's release identity for one meta server. It is DERIVED, never a
// hand-kept literal:
//
//  1. PluginVersion, when the builder injected it (the default external placement);
//  2. moduleVersion(modulePath), when the plugin passes its own module path through FromModule —
//     a plugin compiled INTO the host: its go.mod version is in the host binary's build info;
//  3. the main module's build-info version — a plugin built as its own main module from a tagged
//     module records it;
//  4. "(devel)" — an honest answer for a local/workspace build that records no version.
func version(modulePath string) string {
	if PluginVersion != "" {
		return PluginVersion
	}
	if modulePath != "" {
		if v := moduleVersion(modulePath); v != "" && v != "(devel)" {
			return v
		}
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "(devel)"
}
