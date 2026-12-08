package deploykit

import (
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

	// Collect the candies' MOUNT POINTS (D-VOL-1), dedup by the mount point's name (first wins,
	// outermost box priority), skip excluded names. A mount point declares a guest path and a
	// lease mode, never a sharing class: the volume a deployment mounts there is the
	// deployment's (D-VOL-2), and this box-level list is the IMPLICIT default it starts from —
	// the realized volume takes the mount point's name, and the backing it starts from is
	// exclusive (the deployment's node chooses its own sharing, D-VOL-2).
	seen := make(map[string]bool)
	var mounts []VolumeMount
	for _, candyName := range allCandyNames {
		layer, ok := layers[candyName]
		if !ok || !layer.HasMounts() {
			continue
		}
		for _, mp := range layer.Mounts() {
			if mp.Name == "" || excludeNames[mp.Name] || seen[mp.Name] {
				continue
			}
			seen[mp.Name] = true
			mounts = append(mounts, VolumeMount{
				VolumeName:    volname.BoxVolumeName(boxName, mp.Name),
				ContainerPath: expandVolumeHome(mp.Path, home),
			})
		}
	}

	// Sort by volume name for deterministic output
	sortVolumeMounts(mounts)
	return mounts, nil
}

// expandVolumeHome resolves a guest path's one relative form, a leading `~/`, against the home of
// the box's user (DESIGN D-SCH-7: a guest path is absolute or `~/`, never a variable).
func expandVolumeHome(path, home string) string {
	if strings.HasPrefix(path, "~/") {
		return home + path[1:]
	}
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
