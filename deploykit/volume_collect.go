package deploykit

import (
	"fmt"
	"strings"

	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/volname"
)

// volume_collect.go — the box-VOLUME aggregator (relocated from charly/volumes.go in the
// core-min wave-3 build-cluster split). CollectBoxVolume is a PURE candy-chain walk (spec.Config
// + layers, via BoxCandyChain) producing the deploykit.VolumeMount list, shared by the host
// projector, the build render's data-image label emission, and box-inspect.

// CollectBoxVolume resolves all volumes for a box by traversing the full box chain
// (box -> base -> base's base) and collecting volume declarations from all candies.
// Volumes are deduplicated by name (first declaration wins — outermost box takes priority).
func CollectBoxVolume(cfg *spec.Config, layers map[string]CandyModel, boxName string, home string, excludeNames map[string]bool) ([]VolumeMount, error) {
	// Collect all candy names from the box chain (outermost first) via the
	// shared base-chain walk; propagate a resolution error as before.
	allCandyNames, err := BoxCandyChain(cfg, layers, boxName)
	if err != nil {
		return nil, err
	}

	// Collect volumes, dedup by name (first wins), skip excluded names. A duplicate with a
	// DIFFERENT sharing is a stack defect, not a silent first-wins: a shared store and a
	// per-deploy store are different directories, so the two declarations cannot both hold.
	seenSharing := make(map[string]string)
	declaredBy := make(map[string]string)
	var mounts []VolumeMount
	for _, candyName := range allCandyNames {
		layer, ok := layers[candyName]
		if !ok || !layer.HasVolumes() {
			continue
		}
		for _, vol := range layer.Volume() {
			if excludeNames[vol.Name] {
				continue
			}
			added, err := addVolumeSharing(seenSharing, declaredBy, vol.Name, EffectiveVolumeSharing(vol.Sharing), candyName)
			if err != nil {
				return nil, err
			}
			if !added {
				continue
			}
			mounts = append(mounts, VolumeMount{
				VolumeName:    volname.BoxVolumeName(boxName, vol.Name),
				ContainerPath: expandVolumeHome(vol.Path, home),
				Sharing:       vol.Sharing,
			})
		}
	}

	// Sort by volume name for deterministic output
	sortVolumeMounts(mounts)
	return mounts, nil
}

// addVolumeSharing records a volume's normalized sharing. It returns added=false for a
// duplicate declaration, and an error when the duplicate declares a DIFFERENT sharing —
// a shared store and a per-deploy store are different directories, so the stack cannot
// hold both.
func addVolumeSharing(seen map[string]string, declaredBy map[string]string, name, sharing, candy string) (bool, error) {
	if prev, ok := seen[name]; ok {
		if prev != sharing {
			return false, fmt.Errorf("volume %q: %s declares sharing %q, %s declares sharing %q", name, declaredBy[name], prev, candy, sharing)
		}
		return false, nil
	}
	seen[name] = sharing
	declaredBy[name] = candy
	return true, nil
}

// expandVolumeHome replaces ~ and $HOME with the resolved home directory.
func expandVolumeHome(path, home string) string {
	if strings.HasPrefix(path, "~/") {
		return home + path[1:]
	}
	if path == "~" {
		return home
	}
	path = strings.ReplaceAll(path, "$HOME", home)
	return path
}

// sortVolumeMounts sorts volume mounts by name for deterministic output.
func sortVolumeMounts(mounts []VolumeMount) {
	for i := 0; i < len(mounts)-1; i++ {
		for j := i + 1; j < len(mounts); j++ {
			if mounts[i].VolumeName > mounts[j].VolumeName {
				mounts[i], mounts[j] = mounts[j], mounts[i]
			}
		}
	}
}
