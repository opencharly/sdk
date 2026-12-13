package deploykit

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestUnitCharlyEnvCarriesWhatConfigMountResolves: the encrypted-mount ExecStartPre runs under
// the systemd user manager, so the unit must carry the deploy's own configuration root, deploy
// document and encrypted volume store. Without them the mount reads the manager's own
// configuration root, and with only the root it finds no deployment of a check bed, whose
// deploy lives in its per-bed CHARLY_DEPLOY_CONFIG overlay.
func TestUnitCharlyEnvCarriesWhatConfigMountResolves(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CONFIG_HOME", root)
	dataHome, runtimeDir := t.TempDir(), t.TempDir()
	t.Setenv("CHARLY_DATA_HOME", dataHome)
	t.Setenv("CHARLY_RUNTIME_DIR", runtimeDir)
	stateHome := t.TempDir()
	t.Setenv("CHARLY_STATE_HOME", stateHome)
	overlay := filepath.Join(t.TempDir(), "charly.yml")
	store := "/srv/enc store"

	// A bed: its deploy document is the per-bed overlay on the invocation's RunEnv.
	ctx := spec.WithRunEnv(context.Background(), spec.RunEnv{spec.DeployConfigEnv: overlay})
	got, err := UnitCharlyEnv(ctx, store, "/srv/project")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"CHARLY_CONFIG_HOME=" + root,
		"CHARLY_DATA_HOME=" + dataHome,
		"CHARLY_RUNTIME_DIR=" + runtimeDir,
		"CHARLY_STATE_HOME=" + stateHome,
		"CHARLY_DEPLOY_CONFIG=" + overlay,
		"CHARLY_ENCRYPTED_STORAGE_PATH=" + store,
		"CHARLY_PROJECT_DIR=/srv/project",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("UnitCharlyEnv = %q, want %q", got, want)
	}

	// A plain deploy: its document is the configuration root's own, which CHARLY_CONFIG_HOME
	// already names, so no second variable is carried for it.
	got, err = UnitCharlyEnv(context.Background(), store, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range got {
		if strings.HasPrefix(kv, spec.DeployConfigEnv+"=") {
			t.Errorf("a deploy using the configuration root's document must not carry %s: %q", spec.DeployConfigEnv, got)
		}
		if strings.HasPrefix(kv, spec.ProjectDirEnv+"=") {
			t.Errorf("a deploy with no project directory must not carry %s: %q", spec.ProjectDirEnv, got)
		}
	}
}

// TestQuadletEncryptedMountCarriesCharlyEnv: every UnitCharlyEnv value is rendered into the
// [Service] section, where ExecStartPre runs — including the encrypted volume store, whose
// default derives from the caller's XDG_DATA_HOME and so differs under a manager that does not
// share it. It fails when the renderer emits no environment for the ExecStartPre.
func TestQuadletEncryptedMountCarriesCharlyEnv(t *testing.T) {
	cfg := QuadletConfig{
		BoxName:       "myapp",
		ImageRef:      "ghcr.io/test/myapp:latest",
		Home:          "/home/user/project",
		BindAddress:   "127.0.0.1",
		CharlyBin:     "/usr/local/bin/charly",
		CharlyEnv:     []string{"CHARLY_CONFIG_HOME=/cfg root/charly", "CHARLY_ENCRYPTED_STORAGE_PATH=/data/enc"},
		EncryptedDirs: []string{"/run/enc/myapp"},
	}
	got := GenerateQuadlet(cfg)
	svc := strings.Index(got, "[Service]")
	pre := strings.Index(got, "ExecStartPre=/usr/local/bin/charly config mount myapp")
	for _, line := range []string{`Environment="CHARLY_CONFIG_HOME=/cfg root/charly"`, `Environment="CHARLY_ENCRYPTED_STORAGE_PATH=/data/enc"`} {
		i := strings.Index(got, line)
		if i < 0 || svc < 0 || i < svc || pre < 0 {
			t.Errorf("the [Service] section must carry %s beside the ExecStartPre:\n%s", line, got)
		}
	}
	cfg.EncryptedDirs = nil
	if got := GenerateQuadlet(cfg); strings.Contains(got, "CHARLY_CONFIG_HOME") {
		t.Errorf("a unit that runs no charly must carry no charly environment:\n%s", got)
	}
}
