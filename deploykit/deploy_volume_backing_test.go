package deploykit

import (
	"path/filepath"
	"testing"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/vmshared"
)

// Volume-backing + enc-path resolver tests, folded here from charly/deploy_test.go +
// charly/enc_test.go with the P11 enc-model relocation (tests follow the code, R5).

func TestEncryptedVolumeName(t *testing.T) {
	for _, tt := range []struct{ image, name, want string }{
		{"myapp", "secrets", "charly-myapp-secrets"},
		{"openclaw", "data", "charly-openclaw-data"},
	} {
		if got := EncryptedVolumeName(tt.image, tt.name); got != tt.want {
			t.Errorf("EncryptedVolumeName(%q, %q) = %q, want %q", tt.image, tt.name, got, tt.want)
		}
	}
}

func TestEncryptedCipherDir(t *testing.T) {
	if got, want := EncryptedCipherDir("/data/enc", "myapp", "secrets"), "/data/enc/charly-myapp-secrets/cipher"; got != want {
		t.Errorf("EncryptedCipherDir() = %q, want %q", got, want)
	}
}

func TestEncryptedPlainDir(t *testing.T) {
	if got, want := EncryptedPlainDir("/data/enc", "myapp", "secrets"), "/data/enc/charly-myapp-secrets/plain"; got != want {
		t.Errorf("EncryptedPlainDir() = %q, want %q", got, want)
	}
}

// TestResolveVolumeBacking_HostPath locks the bind/encrypted host-path strategy.
func TestResolveVolumeBacking_HostPath(t *testing.T) {
	const storageDir, encPath, volsPath, imageBox = "charly-app-data", "/enc", "/vols", "app"
	for _, c := range []struct {
		name   string
		dv     vmshared.DeployVolumeConfig
		shared bool
		want   string
	}{
		{"bind-default", vmshared.DeployVolumeConfig{Type: "bind"}, false, filepath.Join(volsPath, storageDir, "data")},
		{"bind-host", vmshared.DeployVolumeConfig{Type: "bind", Host: "/srv/data"}, false, kit.ExpandHostHome("/srv/data")},
		{"encrypted-default", vmshared.DeployVolumeConfig{Type: "encrypted"}, false, EncryptedPlainDir(encPath, storageDir, "data")},
		{"encrypted-host", vmshared.DeployVolumeConfig{Type: "encrypted", Host: "/srv/sec"}, false, filepath.Join(kit.ExpandHostHome("/srv/sec"), "plain")},
		{"shared-bind-host", vmshared.DeployVolumeConfig{Type: "bind", Host: "/srv/models"}, true, kit.ExpandHostHome("/srv/models")},
		{"shared-encrypted-default", vmshared.DeployVolumeConfig{Type: "encrypted"}, true, EncryptedPlainDir(encPath, "shared-"+imageBox, "data")},
		{"shared-bind-auto", vmshared.DeployVolumeConfig{Type: "bind"}, true, filepath.Join(volsPath, "shared", imageBox, "data")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := resolveVolumeHostPath(c.dv, "data", storageDir, c.shared, imageBox, encPath, volsPath); got != c.want {
				t.Errorf("resolveVolumeHostPath = %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolveVolumeBacking: an exclusive label volume stays per-deploy (named or bind); a
// shared one is box-wide (named or bind/encrypted). A deploy entry that names no label is
// not a volume here (ValidateResolvedVolumes rejects it).
func TestResolveVolumeBacking(t *testing.T) {
	const imageBox, deployName, instance = "app", "app", ""
	labelVols := []VolumeMount{
		{VolumeName: DeployVolumePrefix(deployName, instance) + "data", ContainerPath: "/data"},
		{VolumeName: DeployVolumePrefix(deployName, instance) + "cache", ContainerPath: "/cache"},
		{VolumeName: "charly-" + imageBox + "-models", ContainerPath: "/models", Sharing: "shared"},
		{VolumeName: "charly-" + imageBox + "-weights", ContainerPath: "/weights", Sharing: "shared"},
	}
	deployVols := []vmshared.DeployVolumeConfig{
		{Name: "data", Type: "bind", Host: "/srv/data"},
		{Name: "weights", Type: "encrypted", Host: "/srv/weights"},
	}
	volumes, binds := ResolveVolumeBacking(imageBox, deployName, instance, labelVols, deployVols, "/enc", "/vols")

	gotVols := map[string]VolumeMount{}
	for _, v := range volumes {
		gotVols[v.VolumeName] = v
	}
	if _, ok := gotVols[DeployVolumePrefix(deployName, instance)+"cache"]; !ok {
		t.Errorf("exclusive named 'cache' missing: %+v", volumes)
	}
	if _, ok := gotVols[SharedVolumeName(imageBox, "models")]; !ok {
		t.Errorf("shared named 'models' missing: %+v", volumes)
	}
	got := map[string]ResolvedBindMount{}
	for _, b := range binds {
		got[b.Name] = b
	}
	if b, ok := got["data"]; !ok || b.HostPath != kit.ExpandHostHome("/srv/data") || b.ContPath != "/data" || b.Shared {
		t.Errorf("exclusive bind 'data' = %+v", got["data"])
	}
	if b, ok := got["weights"]; !ok || !b.Shared || !b.Encrypted || b.HostPath != filepath.Join(kit.ExpandHostHome("/srv/weights"), "plain") {
		t.Errorf("shared encrypted 'weights' = %+v", got["weights"])
	}
}
