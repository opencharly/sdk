package deploykit

import (
	"fmt"

	"github.com/opencharly/sdk/vmshared"
)

// ValidateResolvedVolumes checks a deployment's local volume placements against the box's
// declared volumes (DESIGN D-VOL-2, D-VAL-17). A placement names a declared volume and never
// restates the container path or the sharing. A bind placement may omit its host, which then
// resolves under the volumes path. An exclusive realized name may not enter the reserved
// shared namespace.
func ValidateResolvedVolumes(imageBox, deployName, instance string, labelVolumes []VolumeMount, deployVolumes []vmshared.DeployVolumeConfig) error {
	declared := make(map[string]VolumeMount, len(labelVolumes))
	for _, vol := range labelVolumes {
		declared[bareLabelVolumeName(vol, imageBox, deployName, instance)] = vol
	}

	for _, dv := range deployVolumes {
		if _, ok := declared[dv.Name]; !ok {
			return fmt.Errorf("volume %q is not declared by box %s", dv.Name, imageBox)
		}
	}

	// An exclusive realized name may not begin with the reserved shared marker (a deploy key
	// such as `shared-foo` would otherwise leak into the shared namespace).
	for name, vol := range declared {
		if EffectiveVolumeSharing(vol.Sharing) != "exclusive" {
			continue
		}
		if realized := DeployVolumePrefix(deployName, instance) + name; IsSharedVolumeName(realized) {
			return fmt.Errorf("volume %q: realized name %q enters the reserved shared namespace; rename the deploy", name, realized)
		}
	}
	return nil
}
