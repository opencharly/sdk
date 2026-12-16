package deploykit

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/vmshared"
	"github.com/opencharly/spec/spec"
)

// An encrypted-backed `mount:` entry is part of the deployment's encrypted plan, at the D-VOL-3
// storage of its implicit volume; a mount of another backing is not.
func TestEncPlanForConfigIncludesEncryptedMounts(t *testing.T) {
	data, run := t.TempDir(), t.TempDir()
	t.Setenv("CHARLY_DATA_HOME", data)
	t.Setenv("CHARLY_RUNTIME_DIR", run)
	dc := &DeployConfig{Deploy: map[string]spec.DeployNode{
		DeployKey("app", "two"): {Mount: map[string]spec.Mount{
			"db":    {Type: VolumeBackingEncrypted},
			"cache": {Type: VolumeBackingBind},
		}},
	}}

	plan, err := EncPlanForConfig(dc, "app", "two", "", "app-two")
	if err != nil {
		t.Fatalf("EncPlanForConfig: %v", err)
	}
	if len(plan) != 1 {
		t.Fatalf("plan = %+v, want exactly the encrypted mount", plan)
	}
	got := plan[0]
	want := spec.EncVolumePlan{
		Name:      "db",
		CipherDir: filepath.Join(data, "volume", "app--two--db"),
		PlainDir:  filepath.Join(run, "volume", "app--two--db"),
		ScopeUnit: "charly-enc-app-two-db",
	}
	if got != want {
		t.Errorf("plan[0] = %+v, want %+v", got, want)
	}
}

// A `volume:` entry and a mount of the same name would share one scope unit; refuse.
func TestEncPlanForConfigRefusesOneNameTwice(t *testing.T) {
	t.Setenv("CHARLY_DATA_HOME", t.TempDir())
	t.Setenv("CHARLY_RUNTIME_DIR", t.TempDir())
	dc := &DeployConfig{Deploy: map[string]spec.DeployNode{
		DeployKey("app", ""): {
			Volume: []vmshared.DeployVolumeConfig{{Name: "db", Type: VolumeBackingEncrypted}},
			Mount:  map[string]spec.Mount{"db": {Type: VolumeBackingEncrypted}},
		},
	}}
	if _, err := EncPlanForConfig(dc, "app", "", "", "app"); err == nil || !strings.Contains(err.Error(), `"db"`) {
		t.Fatalf("err = %v, want a refusal naming the volume", err)
	}
}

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

// An encrypted `mount:` entry is an implicit inner node configured by `type` and `host` (D-VOL-2):
// with a `host`, its cipher is stored at that directory; its plaintext stays at the runtime root's
// volume/<R> (D-VOL-3).
func TestEncPlanForConfigEncryptedMountUsesItsHost(t *testing.T) {
	data, run, host := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CHARLY_DATA_HOME", data)
	t.Setenv("CHARLY_RUNTIME_DIR", run)
	dc := &DeployConfig{Deploy: map[string]spec.DeployNode{
		DeployKey("app", "two"): {Mount: map[string]spec.Mount{
			"db": {Type: VolumeBackingEncrypted, Host: spec.HostPath(host)},
		}},
	}}

	plan, err := EncPlanForConfig(dc, "app", "two", "", "app-two")
	if err != nil {
		t.Fatalf("EncPlanForConfig: %v", err)
	}
	if len(plan) != 1 {
		t.Fatalf("plan = %+v, want exactly the encrypted mount", plan)
	}
	got := plan[0]
	want := spec.EncVolumePlan{
		Name:      "db",
		CipherDir: host,
		PlainDir:  filepath.Join(run, "volume", "app--two--db"),
		ScopeUnit: "charly-enc-app-two-db",
	}
	if got != want {
		t.Errorf("plan[0] = %+v, want %+v", got, want)
	}
}
