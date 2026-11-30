package deploykit

import (
	"fmt"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/vmshared"
)

// ValidateResolvedVolumes checks a deployment's local volume placements against the box's
// declared volumes (DESIGN D-VOL-2, D-VAL-17). A placement names a declared volume; it never
// restates the container path or the sharing; a bind placement states its host. An exclusive
// realized name may not enter the reserved shared namespace.
func ValidateResolvedVolumes(imageBox, deployName, instance string, labelVolumes []VolumeMount, deployVolumes []vmshared.DeployVolumeConfig) error {
	declared := make(map[string]VolumeMount, len(labelVolumes))
	for _, vol := range labelVolumes {
		sharing := EffectiveVolumeSharing(vol.Sharing)
		var short string
		if sharing == "shared" {
			short = kit.BareVolumeName(vol.VolumeName, imageBox, "")
		} else {
			short = strings.TrimPrefix(vol.VolumeName, DeployVolumePrefix(deployName, instance))
			if short == vol.VolumeName {
				short = strings.TrimPrefix(vol.VolumeName, "charly-"+imageBox+"-")
			}
		}
		declared[short] = vol
	}

	for _, dv := range deployVolumes {
		if _, ok := declared[dv.Name]; !ok {
			return fmt.Errorf("volume %q is not declared by box %s", dv.Name, imageBox)
		}
		if dv.Type == "bind" && dv.Host == "" {
			return fmt.Errorf("volume %q: type bind requires host", dv.Name)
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
