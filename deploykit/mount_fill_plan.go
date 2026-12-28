package deploykit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/opencharly/spec/spec"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/stepkit"
)

// mount_fill_plan.go — the persisted fill plan (#MountFillPlan): what `charly config` writes for a
// deployment's unit to run once its container is up (D-PULL-1 command rows).

// MountFillPlanPath is where the fill plan of the deployment whose container is `container` lives.
func MountFillPlanPath(stateRoot, container string) string {
	return filepath.Join(stateRoot, "fill", kit.SanitizeDeployName(container)+".json")
}

// WriteMountFillPlan writes the deployment's plan; a plan with no mount removes the file, so a
// deployment whose rows are gone runs nothing.
func WriteMountFillPlan(stateRoot, container string, plan spec.MountFillPlan) error {
	path := MountFillPlanPath(stateRoot, container)
	if len(plan.Mounts) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing the fill plan: %w", err)
		}
		return nil
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return fmt.Errorf("encoding the fill plan: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("writing the fill plan: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("writing the fill plan: %w", err)
	}
	return nil
}

// ReadMountFillPlan reads the deployment's plan.
func ReadMountFillPlan(stateRoot, container string) (spec.MountFillPlan, error) {
	var plan spec.MountFillPlan
	data, err := os.ReadFile(MountFillPlanPath(stateRoot, container))
	if err != nil {
		return plan, fmt.Errorf("reading the fill plan: %w", err)
	}
	if err := json.Unmarshal(data, &plan); err != nil {
		return plan, fmt.Errorf("decoding the fill plan: %w", err)
	}
	return plan, nil
}

// MountFillTimeout is how long the plan's foreground rows may take together, the sum of their
// `timeout:`: what a unit adds to its start timeout. A background row holds no start.
func MountFillTimeout(plan spec.MountFillPlan) (time.Duration, error) {
	var total time.Duration
	for _, mount := range plan.Mounts {
		for _, row := range mount.Pull {
			alt, arm, err := DecodePull(row)
			if err != nil {
				return 0, fmt.Errorf("volume %q: %w", mount.Volume, err)
			}
			if arm != PullCommand || alt.Command.Background {
				continue
			}
			d, err := stepkit.Timeout(alt.Command.Timeout)
			if err != nil {
				return 0, fmt.Errorf("volume %q: %w", mount.Volume, err)
			}
			total += d
		}
	}
	return total, nil
}
