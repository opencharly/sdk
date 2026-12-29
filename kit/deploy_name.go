package kit

import (
	"strings"

	"github.com/opencharly/spec/volname"
)

// SanitizeDeployName turns a deploy name like "vm:arch" or "stack.web.db"
// into a shell-safe, path-safe, kubeconfig-context-safe identifier.
// Colons and dots are replaced with dashes; that keeps the semantics
// identifiable ("vm:arch" → "vm-arch") without breaking file paths.
//
// P12a: relocated from charly/k3s_post.go, which had the sole definition for
// four core call sites (K3sPostProvision, checkvars.go's DEPLOY_NAME var,
// data.go's artifact key, and the VM live check's DEPLOY_NAME — now
// candy/plugin-check's pluginCheckLiveVM) — promoted here so this file's own
// ResolveCheckVarsRuntime can call it without a core import.

func SanitizeDeployName(s string) string {
	r := strings.NewReplacer(":", "-", ".", "-", "/", "-")
	return r.Replace(s)
}

// BareVolumeName strips the "charly-<box>[-<instance>]-" prefix from a resolved
// volume name.
//
// It is a pure string helper, which mergeRuntimeVars calls.
func BareVolumeName(volumeName, boxName, instance string) string {
	// The shared-namespace prefix is spec/volname's, not a literal here (D-VOL-3).
	if p := volname.SharedVolumePrefix(boxName); strings.HasPrefix(volumeName, p) {
		return volumeName[len(p):]
	}
	if instance != "" {
		if p := "charly-" + boxName + "-" + instance + "-"; strings.HasPrefix(volumeName, p) {
			return volumeName[len(p):]
		}
	}
	// The box scope is spec/volname's rule too (D-VOL-3) — one home for the label's name.
	return volname.BareBoxVolumeName(volumeName, boxName)
}
