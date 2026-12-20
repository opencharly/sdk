package artifactkit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"testing"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/image-spec/specs-go"
	"github.com/opencontainers/image-spec/specs-go/v1"
)

func TestReleaseExecutableMatchesSelectedImage(t *testing.T) {
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	for _, tc := range []struct {
		name, arch, path, variant string
		mode                      int64
		want, second, trailer     bool
	}{
		{name: "matching", arch: "amd64", path: "plugin", mode: 0755, want: true},
		{name: "wrong platform", arch: "arm64", path: "plugin", mode: 0755},
		{name: "wrong config variant", arch: "amd64", path: "plugin", variant: "v2", mode: 0755},
		{name: "wrong name", arch: "amd64", path: "not-plugin", mode: 0755},
		{name: "not executable", arch: "amd64", path: "plugin", mode: 0644},
		{name: "extra archive member", arch: "amd64", path: "plugin", mode: 0755, second: true},
		{name: "trailing bytes", arch: "amd64", path: "plugin", mode: 0755, trailer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := storekit.OpenStoreDir(t.TempDir())
			var layer bytes.Buffer
			z := gzip.NewWriter(&layer)
			tw := tar.NewWriter(z)
			payload := []byte("fixture, never executed")
			if err := tw.WriteHeader(&tar.Header{Name: tc.path, Typeflag: tar.TypeReg, Mode: tc.mode, Size: int64(len(payload))}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(payload); err != nil {
				t.Fatal(err)
			}
			if tc.second {
				if err := tw.WriteHeader(&tar.Header{Name: "extra", Typeflag: tar.TypeReg, Mode: 0644}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.trailer {
				if _, err := z.Write([]byte("unexpected trailer")); err != nil {
					t.Fatal(err)
				}
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			image := v1.Image{Platform: v1.Platform{OS: "linux", Architecture: tc.arch, Variant: tc.variant}, Config: v1.ImageConfig{Entrypoint: []string{"/plugin"}}}
			config, err := json.Marshal(image)
			if err != nil {
				t.Fatal(err)
			}
			m := v1.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageManifest,
				Config: releaseTestBlob(t, st, v1.MediaTypeImageConfig, config),
				Layers: []v1.Descriptor{releaseTestBlob(t, st, v1.MediaTypeImageLayerGzip, layer.Bytes())}}
			manifest, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			selected := releaseTestBlob(t, st, v1.MediaTypeImageManifest, manifest)
			selected.Platform = &platform
			got, err := releaseExecutable(st, selectedRelease{Index: selected.Digest, Image: selected})
			if tc.want && (err != nil || !bytes.Equal(got, payload)) {
				t.Fatalf("selected binary %q: %v", got, err)
			}
			if !tc.want && (err == nil || got != nil) {
				t.Fatalf("bad platform image admitted: %q, %v", got, err)
			}
		})
	}
}
