package deploykit

import (
	"strings"
	"testing"
)

func TestLeaseUnits(t *testing.T) {
	unit := GenerateVolumeLeaseUnit("charly-app", "app", []string{"/state/volume/a.lease"})
	for _, want := range []string{"StopWhenUnneeded=yes", "Type=notify", "ExecStart=:flock -w 10 /state/volume/a.lease sh -c ", "systemd-notify --ready"} {
		if !strings.Contains(unit, want) {
			t.Errorf("holder unit lacks %q:\n%s", want, unit)
		}
	}
	quadlet := GenerateQuadlet(QuadletConfig{BoxName: "app", ImageRef: "img", LeaseLocks: []string{"/state/volume/a.lease"}})
	if !strings.Contains(quadlet, "BindsTo=charly-app-lease.service\nAfter=charly-app-lease.service\n") {
		t.Errorf("container unit does not require its holder:\n%s", quadlet)
	}
	if strings.Contains(GenerateQuadlet(QuadletConfig{BoxName: "app", ImageRef: "img"}), "-lease.service") {
		t.Error("a deployment with no exclusive volume requires a holder")
	}
}
