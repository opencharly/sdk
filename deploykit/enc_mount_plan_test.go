package deploykit

import (
	"testing"
)

// TestDeploymentVolumeIdentity: the instance joins the box path as one further dotted segment.
func TestDeploymentVolumeIdentity(t *testing.T) {
	for _, tc := range []struct{ box, instance, want string }{
		{"app", "", "app"},
		{"app", "inst", "app.inst"},
		{"charly.check-docs", "", "charly.check-docs"},
	} {
		if got := DeploymentVolumeIdentity(tc.box, tc.instance); got != tc.want {
			t.Errorf("DeploymentVolumeIdentity(%q,%q)=%q want %q", tc.box, tc.instance, got, tc.want)
		}
	}
}
