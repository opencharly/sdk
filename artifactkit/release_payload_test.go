package artifactkit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/image-spec/specs-go"
	"github.com/opencontainers/image-spec/specs-go/v1"
)

func TestReleaseExecutableMatchesSelectedImage(t *testing.T) {
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	for _, tc := range []struct {
		name, arch, path, variant, configOS, entrypoint, configMedia, layerMedia string
		mode                                                                     int64
		want, second, trailer, nonRegular, extraArg                              bool
		wantError                                                                string
	}{
		{name: "matching", arch: "amd64", path: "plugin", mode: 0755, want: true},
		{name: "wrong platform", arch: "arm64", path: "plugin", mode: 0755},
		{name: "wrong config OS", arch: "amd64", configOS: "windows", path: "plugin", mode: 0755},
		{name: "wrong config variant", arch: "amd64", path: "plugin", variant: "v2", mode: 0755},
		{name: "wrong entry point", arch: "amd64", entrypoint: "/not-plugin", path: "plugin", mode: 0755},
		{name: "extra entry point argument", arch: "amd64", path: "plugin", mode: 0755, extraArg: true},
		{name: "wrong config media type", arch: "amd64", configMedia: v1.MediaTypeEmptyJSON, path: "plugin", mode: 0755},
		{name: "wrong layer media type", arch: "amd64", layerMedia: v1.MediaTypeImageLayer, path: "plugin", mode: 0755},
		{name: "wrong name", arch: "amd64", path: "not-plugin", mode: 0755},
		{name: "not executable", arch: "amd64", path: "plugin", mode: 0644},
		{name: "non-regular member with data", arch: "amd64", path: "plugin", mode: 0755, nonRegular: true, wantError: "plugin image has no valid executable member"},
		{name: "extra archive member", arch: "amd64", path: "plugin", mode: 0755, second: true, wantError: "plugin image must contain only its executable"},
		{name: "trailing bytes", arch: "amd64", path: "plugin", mode: 0755, trailer: true, wantError: "invalid trailer after the plugin image archive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := storekit.OpenStoreDir(t.TempDir())
			var layer bytes.Buffer
			z := gzip.NewWriter(&layer)
			tw := tar.NewWriter(z)
			payload := []byte("fixture, never executed")
			typeflag := byte(tar.TypeReg)
			if tc.nonRegular {
				// Unlike a directory or link, this tar type can carry bytes
				// so it isolates the regular-file check from the size check.
				typeflag = tar.TypeCont
			}
			if err := tw.WriteHeader(&tar.Header{Name: tc.path, Typeflag: typeflag, Mode: tc.mode, Size: int64(len(payload))}); err != nil {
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
			configOS, entrypoint := tc.configOS, tc.entrypoint
			if configOS == "" {
				configOS = "linux"
			}
			if entrypoint == "" {
				entrypoint = "/plugin"
			}
			configMedia, layerMedia := tc.configMedia, tc.layerMedia
			if configMedia == "" {
				configMedia = v1.MediaTypeImageConfig
			}
			if layerMedia == "" {
				layerMedia = v1.MediaTypeImageLayerGzip
			}
			args := []string{entrypoint}
			if tc.extraArg {
				args = append(args, "extra")
			}
			image := v1.Image{Platform: v1.Platform{OS: configOS, Architecture: tc.arch, Variant: tc.variant}, Config: v1.ImageConfig{Entrypoint: args}}

			config, err := json.Marshal(image)
			if err != nil {
				t.Fatal(err)
			}
			m := v1.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageManifest,
				Config: releaseTestBlob(t, st, configMedia, config),
				Layers: []v1.Descriptor{releaseTestBlob(t, st, layerMedia, layer.Bytes())}}
			manifest, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			selected := releaseTestBlob(t, st, v1.MediaTypeImageManifest, manifest)
			selected.Platform = &platform
			got, err := releaseExecutable(st, selected, platform)
			if tc.want && (err != nil || !bytes.Equal(got, payload)) {
				t.Fatalf("selected binary %q: %v", got, err)
			}
			if !tc.want && (err == nil || got != nil || (tc.wantError != "" && !strings.Contains(err.Error(), tc.wantError))) {
				t.Fatalf("bad platform image admitted: %q, %v", got, err)
			}
		})
	}
}
