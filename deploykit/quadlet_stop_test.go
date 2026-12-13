package deploykit

import (
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestStopTimeoutSeconds(t *testing.T) {
	services := []spec.CapabilityService{{Name: "a", StopTimeout: "120"}, {Name: "b"}, {Name: "c", StopTimeout: "1m"}, {Name: "d", StopTimeout: "1500ms"}}
	got, err := StopTimeoutSeconds(services)
	if err != nil || got != 182 {
		t.Errorf("StopTimeoutSeconds = %d, %v; want 182", got, err)
	}
	if _, err := StopTimeoutSeconds([]spec.CapabilityService{{Name: "bad", StopTimeout: "soon"}}); err == nil {
		t.Error("an unreadable stop_timeout is accepted")
	}
}

// TestGenerateQuadlet_StopTimeout proves the unit outwaits the host's own stop default: the
// engine gets the services' timeout and systemd waits longer than the engine.
func TestGenerateQuadlet_StopTimeout(t *testing.T) {
	for _, tc := range []struct {
		seconds      int
		want, absent []string
	}{
		{seconds: 120, want: []string{"\nStopTimeout=120\n", "\nTimeoutStopSec=150\n"}},
		{seconds: 0, want: []string{"\nTimeoutStopSec=40\n"}, absent: []string{"\nStopTimeout="}},
	} {
		unit := GenerateQuadlet(QuadletConfig{BoxName: "app", ImageRef: "localhost/app:1", StopTimeout: tc.seconds})
		for _, w := range tc.want {
			if !strings.Contains(unit, w) {
				t.Errorf("StopTimeout %d: the unit lacks %q:\n%s", tc.seconds, w, unit)
			}
		}
		for _, a := range tc.absent {
			if strings.Contains(unit, a) {
				t.Errorf("StopTimeout %d: the unit carries %q", tc.seconds, a)
			}
		}
	}
}
