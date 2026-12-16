package deploykit

import (
	"testing"

	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

// Relocated from charly/volumes_test.go in the core-min wave-3 build-cluster split, alongside
// sortVolumeMounts (volume_collect.go). The guest-path arms cover ExpandGuestPath (guest_path.go),
// the ONE implementation of D-SCH-7's `~/` rule.

func TestExpandGuestPath(t *testing.T) {
	tests := []struct {
		path string
		home string
		want string
	}{
		{"~/.ollama", "/home/user", "/home/user/.ollama"},
		// A bare `~` is not a #GuestPath either; it is left for the loader to refuse.
		{"~", "/home/user", "~"},
		{"/absolute/path", "/home/user", "/absolute/path"},
		// A guest path is absolute or `~/` and never a variable (D-SCH-7; the schema's #GuestPath
		// refuses one), so a variable form is returned as written — the loader refuses it, and the
		// resolver never legitimizes it by expanding it.
		{"$HOME/.config", "/home/user", "$HOME/.config"},
		{"${HOME}/.config", "/home/user", "${HOME}/.config"},
		// Without a known home the relative form is returned unchanged, for the consumer to refuse.
		{"~/.ollama", "", "~/.ollama"},
	}
	for _, tt := range tests {
		t.Run(tt.path+"@"+tt.home, func(t *testing.T) {
			got := ExpandGuestPath(tt.path, tt.home)
			if got != tt.want {
				t.Errorf("ExpandGuestPath(%q, %q) = %q, want %q", tt.path, tt.home, got, tt.want)
			}
		})
	}
}

func TestSortVolumeMounts(t *testing.T) {
	mounts := []VolumeMount{
		{VolumeName: "charly-app-z", ContainerPath: "/z"},
		{VolumeName: "charly-app-a", ContainerPath: "/a"},
		{VolumeName: "charly-app-m", ContainerPath: "/m"},
	}
	sortVolumeMounts(mounts)
	if mounts[0].VolumeName != "charly-app-a" || mounts[1].VolumeName != "charly-app-m" || mounts[2].VolumeName != "charly-app-z" {
		t.Errorf("sortVolumeMounts() result: %v", mounts)
	}
}

// TestCollectBoxVolume_FirstWinsPerMountPoint pins the dedup: two candies in one box declaring the
// same mount point name yield ONE implicit volume, taken from the first candy in the chain — the
// collector's `seen[mp.Name]` guard. Without the guard both would reach the deploy as the same
// realized volume name at two paths.
func TestCollectBoxVolume_FirstWinsPerMountPoint(t *testing.T) {
	cfg := boxCfg(map[string][]string{"demo": {"a", "b"}})
	mounts := func(path string) spec.RawBody {
		return rawbody.Encode(map[string]spec.MountPoint{"data": {Path: spec.GuestPath(path)}}, "mounts")
	}
	layers := map[string]CandyModel{
		"a": NewSpecCandyModel(
			spec.CandyModel{Name: "a"},
			spec.CandyView{Name: "a", Volumes: mounts("/data/a")},
		),
		"b": NewSpecCandyModel(
			spec.CandyModel{Name: "b"},
			spec.CandyView{Name: "b", Volumes: mounts("/data/b")},
		),
	}
	got, err := CollectBoxVolume(cfg, layers, "demo", nil, "/home/user", nil)
	if err != nil {
		t.Fatalf("CollectBoxVolume() error = %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("CollectBoxVolume() = %+v, want one implicit volume for the duplicated mount point", got)
	}
	if got[0].ContainerPath != "/data/a" {
		t.Errorf("ContainerPath = %q, want the first candy's /data/a (first wins)", got[0].ContainerPath)
	}
}
