package deploykit

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestRenderMount_SELinuxAndReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name     string
		in       MountRenderInput
		selinux  bool
		wantLbl  string
		wantOpts []string
		wantArg  string
	}{
		{
			name:     "selinux private writable",
			in:       MountRenderInput{Source: "charly-db", Target: "/var/lib/db"},
			selinux:  true,
			wantLbl:  SELinuxLabelPrivate,
			wantOpts: []string{"Z"},
			wantArg:  "charly-db:/var/lib/db:Z",
		},
		{
			name:     "selinux shared read-only",
			in:       MountRenderInput{Source: "charly-models", Target: "/models", Shared: true, ReadOnly: true},
			selinux:  true,
			wantLbl:  SELinuxLabelShared,
			wantOpts: []string{"z", "ro"},
			wantArg:  "charly-models:/models:z,ro",
		},
		{
			name:     "host without selinux renders no label",
			in:       MountRenderInput{Source: "/srv/data", Target: "/data", Backing: VolumeBackingBind},
			selinux:  false,
			wantLbl:  "",
			wantOpts: nil,
			wantArg:  "/srv/data:/data",
		},
		{
			name:     "read-only without selinux",
			in:       MountRenderInput{Source: "/srv/ro", Target: "/ro", Backing: VolumeBackingBind, ReadOnly: true},
			selinux:  false,
			wantLbl:  "",
			wantOpts: []string{"ro"},
			wantArg:  "/srv/ro:/ro:ro",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RenderMount(tc.in, MountRenderOptions{SELinux: tc.selinux})
			if err != nil {
				t.Fatalf("RenderMount(): %v", err)
			}
			if got.SELinuxLabel != tc.wantLbl {
				t.Errorf("SELinuxLabel = %q, want %q", got.SELinuxLabel, tc.wantLbl)
			}
			if !reflect.DeepEqual(got.Options(), tc.wantOpts) {
				t.Errorf("Options() = %v, want %v", got.Options(), tc.wantOpts)
			}
			if got.PodmanArg() != tc.wantArg {
				t.Errorf("PodmanArg() = %q, want %q", got.PodmanArg(), tc.wantArg)
			}
		})
	}
}

func TestRenderMount_Validation(t *testing.T) {
	if _, err := RenderMount(MountRenderInput{Target: "/data"}, MountRenderOptions{}); err == nil {
		t.Error("empty source: want an error")
	}
	if _, err := RenderMount(MountRenderInput{Source: "vol"}, MountRenderOptions{}); err == nil {
		t.Error("empty target: want an error")
	}
	if _, err := RenderMount(MountRenderInput{Source: "vol", Target: "/data", Backing: "nope"}, MountRenderOptions{}); err == nil {
		t.Error("unknown backing: want an error")
	}
}

func TestRenderNamedVolumeAndBindMount(t *testing.T) {
	vol, err := RenderNamedVolume(VolumeMount{VolumeName: "charly-models", ContainerPath: "/models", Sharing: "shared"}, MountRenderOptions{SELinux: true})
	if err != nil {
		t.Fatalf("RenderNamedVolume(): %v", err)
	}
	if vol.SELinuxLabel != SELinuxLabelShared {
		t.Errorf("a shared volume must render a shared label: %+v", vol)
	}
	exclusive, err := RenderNamedVolume(VolumeMount{VolumeName: "charly-db", ContainerPath: "/var/lib/db"}, MountRenderOptions{SELinux: true})
	if err != nil {
		t.Fatalf("RenderNamedVolume(): %v", err)
	}
	if exclusive.SELinuxLabel != SELinuxLabelPrivate {
		t.Errorf("an exclusive volume label = %q, want %q", exclusive.SELinuxLabel, SELinuxLabelPrivate)
	}

	bm, err := RenderBindMount(ResolvedBindMount{Name: "secrets", HostPath: "/srv/sec/plain", ContPath: "/secrets", Encrypted: true, ReadOnly: true}, MountRenderOptions{SELinux: true})
	if err != nil {
		t.Fatalf("RenderBindMount(): %v", err)
	}
	if bm.Backing != VolumeBackingEncrypted || !bm.ReadOnly {
		t.Errorf("bind mount render = %+v", bm)
	}
	if bm.PodmanArg() != "/srv/sec/plain:/secrets:Z,ro" {
		t.Errorf("PodmanArg() = %q", bm.PodmanArg())
	}
}

func TestMountWritable(t *testing.T) {
	yes := true
	no := false
	if !MountWritable(spec.Mount{}) {
		t.Error("an absent writable must be writable")
	}
	if !MountWritable(spec.Mount{Writable: &yes}) {
		t.Error("writable: true must be writable")
	}
	if MountWritable(spec.Mount{Writable: &no}) {
		t.Error("writable: false must be read-only")
	}
}

func TestSELinuxEnabledAt(t *testing.T) {
	present := filepath.Join(t.TempDir(), "enforce")
	if err := os.WriteFile(present, []byte("1\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if !selinuxEnabledAt(present) {
		t.Error("selinuxEnabledAt(a present enforce file) = false, want true")
	}
	if selinuxEnabledAt(filepath.Join(t.TempDir(), "absent")) {
		t.Error("selinuxEnabledAt(an absent enforce file) = true, want false")
	}
}
