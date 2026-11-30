package deploykit

import (
	"strings"
	"testing"

	"github.com/opencharly/sdk/vmshared"
)

// TestValidateResolvedVolumes covers each placement rule: a declared name, a bind host,
// and the reserved shared namespace for an exclusive realized name.
func TestValidateResolvedVolumes(t *testing.T) {
	base := []VolumeMount{
		{VolumeName: "charly-app-data", ContainerPath: "/data"},
		{VolumeName: "charly-app-models", ContainerPath: "/models", Sharing: "shared"},
	}

	if err := ValidateResolvedVolumes("app", "app", "", base, []vmshared.DeployVolumeConfig{{Name: "data", Type: "bind", Host: "/srv/data"}}); err != nil {
		t.Fatalf("valid placement rejected: %v", err)
	}

	if err := ValidateResolvedVolumes("app", "app", "", base, []vmshared.DeployVolumeConfig{{Name: "nope"}}); err == nil || !strings.Contains(err.Error(), "not declared") {
		t.Errorf("undeclared placement error = %v, want 'not declared'", err)
	}

	if err := ValidateResolvedVolumes("app", "app", "", base, []vmshared.DeployVolumeConfig{{Name: "data", Type: "bind"}}); err == nil || !strings.Contains(err.Error(), "requires host") {
		t.Errorf("bind without host error = %v, want 'requires host'", err)
	}

	if err := ValidateResolvedVolumes("app", "shared", "", base, nil); err == nil || !strings.Contains(err.Error(), "reserved shared namespace") {
		t.Errorf("reserved-namespace error = %v, want 'reserved shared namespace'", err)
	}
}
