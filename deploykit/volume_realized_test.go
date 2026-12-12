package deploykit

import (
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestRealizedVolumeName(t *testing.T) {
	for _, tc := range []struct {
		name       string
		deployment string
		key        string
		mount      spec.Mount
		want       string
		wantErr    bool
	}{
		{"implicit inner node", "stack.web", "db", spec.Mount{}, "stack--web--db", false},
		{"top-level node", "stack.web", "models", spec.Mount{Name: "models"}, "models", false},
		{"top-level dotted identity", "stack.web", "models", spec.Mount{Name: "data.store"}, "data--store", false},
		{"implicit needs a deployment", "", "db", spec.Mount{}, "", true},
		{"implicit needs a mount key", "stack.web", "", spec.Mount{}, "", true},
		{"a non-string name is invalid", "stack.web", "db", spec.Mount{Name: 7}, "", true},
		{"an empty name is invalid", "stack.web", "db", spec.Mount{Name: ""}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RealizedVolumeName(tc.deployment, tc.key, tc.mount)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("RealizedVolumeName() = %q, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("RealizedVolumeName(): %v", err)
			}
			if got != tc.want {
				t.Errorf("RealizedVolumeName() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVolumeStorageFor(t *testing.T) {
	got, err := VolumeStorageFor("app--data", "/data", "/run")
	if err != nil {
		t.Fatalf("VolumeStorageFor(): %v", err)
	}
	if got.Name != "app--data" {
		t.Errorf("Name = %q", got.Name)
	}
	if want := "charly-app--data"; got.EngineVolume != want {
		t.Errorf("EngineVolume = %q, want %q", got.EngineVolume, want)
	}
	if want := filepath.Join("/data", "volume", "app--data"); got.DataDir != want {
		t.Errorf("DataDir = %q, want %q", got.DataDir, want)
	}
	if want := filepath.Join("/run", "volume", "app--data"); got.EncryptedPlainDir != want {
		t.Errorf("EncryptedPlainDir = %q, want %q", got.EncryptedPlainDir, want)
	}

	for _, tc := range []struct {
		backing string
		want    string
	}{
		{"", got.DataDir}, // #VolumeFields.type defaults to bind
		{VolumeBackingNamed, got.EngineVolume},
		{VolumeBackingBind, got.DataDir},
		{VolumeBackingEncrypted, got.EncryptedPlainDir},
	} {
		path, err := got.Path(tc.backing)
		if err != nil {
			t.Errorf("Path(%q): %v", tc.backing, err)
		}
		if path != tc.want {
			t.Errorf("Path(%q) = %q, want %q", tc.backing, path, tc.want)
		}
	}
	if _, err := got.Path("bogus"); err == nil {
		t.Error("Path(bogus): want an error")
	}

	if _, err := VolumeStorageFor("", "/data", "/run"); err == nil {
		t.Error("VolumeStorageFor(\"\"): want an error")
	}
	if _, err := VolumeStorageFor("a/b", "/data", "/run"); err == nil {
		t.Error("VolumeStorageFor(\"a/b\"): want an error")
	}
}

func TestVolumeStorageForHost(t *testing.T) {
	dataHome := t.TempDir()
	runtimeDir := t.TempDir()
	t.Setenv("CHARLY_DATA_HOME", dataHome)
	t.Setenv("CHARLY_RUNTIME_DIR", runtimeDir)

	got, err := VolumeStorageForHost("models")
	if err != nil {
		t.Fatalf("VolumeStorageForHost(): %v", err)
	}
	if want := filepath.Join(dataHome, "volume", "models"); got.DataDir != want {
		t.Errorf("DataDir = %q, want %q", got.DataDir, want)
	}
	if want := filepath.Join(runtimeDir, "volume", "models"); got.EncryptedPlainDir != want {
		t.Errorf("EncryptedPlainDir = %q, want %q", got.EncryptedPlainDir, want)
	}
}
