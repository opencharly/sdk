package artifactkit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	"github.com/opencontainers/image-spec/specs-go/v1"
)

func TestReadReleaseMetadataAndLayerBounds(t *testing.T) {
	store := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	imageConfig := v1.Image{Platform: platform, Config: v1.ImageConfig{Entrypoint: []string{"/plugin"}}}
	cfg, err := json.Marshal(imageConfig)
	if err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	if _, err := gzipWriter.Write(testArchive(t, "plugin", []byte("inert"))); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	serialize := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	manifest := func(artifact string, config, layer v1.Descriptor, mutate func(*v1.Manifest)) v1.Descriptor {
		m := v1.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageManifest, ArtifactType: artifact, Config: config, Layers: []v1.Descriptor{layer}}
		if mutate != nil {
			mutate(&m)
		}
		d := releaseTestBlob(t, store, v1.MediaTypeImageManifest, serialize(m))
		d.ArtifactType = artifact
		if artifact == "" {
			d.Platform = &platform
		}
		return d
	}
	image := func(mutate func(*v1.Manifest)) v1.Descriptor {
		return manifest("", releaseTestBlob(t, store, v1.MediaTypeImageConfig, cfg), releaseTestBlob(t, store, v1.MediaTypeImageLayerGzip, compressed.Bytes()), mutate)
	}
	candy := func(mutate func(*v1.Manifest)) v1.Descriptor {
		return manifest(candyType, releaseTestBlob(t, store, v1.MediaTypeEmptyJSON, []byte("{}")), releaseTestBlob(t, store, "application/yaml", []byte("plugin-fixture: {}\n")), mutate)
	}
	defaults := []v1.Descriptor{image(nil), candy(nil), releaseTestManifest(t, store, cueType, testArchive(t, "fixture.cue", []byte("package fixture\n"))), releaseTestManifest(t, store, documentType, []byte("plugin: {}\n"))}
	for _, tc := range []struct {
		name, want string
		amend      func(*v1.Index)
	}{
		{"wrong raw index version", "invalid OCI release index", func(i *v1.Index) { i.SchemaVersion = 1 }},
		{"wrong raw index media type", "invalid OCI release index", func(i *v1.Index) { i.MediaType = v1.MediaTypeImageManifest }},
		{"wrong child descriptor media type", "invalid release descriptor", func(i *v1.Index) { i.Manifests[1].MediaType = v1.MediaTypeImageIndex }},
		{"zero child size", "invalid release descriptor", func(i *v1.Index) { i.Manifests[1].Size = 0 }},
		{"invalid child digest", "invalid release descriptor", func(i *v1.Index) { i.Manifests[1].Digest = "invalid" }},
		{"metadata manifest over limit", "invalid release manifest descriptor", func(i *v1.Index) { i.Manifests[1].Size = releaseMetadataLimit + 1 }},
		{"wrong metadata artifact role", "invalid release manifest", func(i *v1.Index) { i.Manifests[1] = candy(func(m *v1.Manifest) { m.ArtifactType = documentType }) }},
		{"wrong raw manifest version", "invalid release manifest", func(i *v1.Index) { i.Manifests[1] = candy(func(m *v1.Manifest) { m.SchemaVersion = 1 }) }},
		{"wrong raw manifest media type", "invalid release manifest", func(i *v1.Index) {
			i.Manifests[1] = candy(func(m *v1.Manifest) { m.MediaType = v1.MediaTypeImageIndex })
		}},
		{"metadata config over limit", "invalid release manifest", func(i *v1.Index) {
			i.Manifests[1] = candy(func(m *v1.Manifest) { m.Config.Size = releaseMetadataLimit + 1 })
		}},
		{"missing metadata config blob", "verify release metadata config", func(i *v1.Index) {
			i.Manifests[1] = candy(func(m *v1.Manifest) { m.Config.Digest = digest.FromString("not stored") })
		}},
		{"metadata config size mismatch", "does not match its OCI descriptor", func(i *v1.Index) {
			i.Manifests[1] = candy(func(m *v1.Manifest) { m.Config.Size++ })
		}},
		{"metadata layer over limit", "invalid release metadata layer", func(i *v1.Index) {
			i.Manifests[1] = candy(func(m *v1.Manifest) { m.Layers[0].Size = releaseMetadataLimit + 1 })
		}},
		{"metadata with zero layers", "invalid release metadata layer", func(i *v1.Index) { i.Manifests[1] = candy(func(m *v1.Manifest) { m.Layers = nil }) }},
		{"metadata with two layers", "invalid release metadata layer", func(i *v1.Index) {
			i.Manifests[1] = candy(func(m *v1.Manifest) { m.Layers = append(m.Layers, m.Layers[0]) })
		}},
		{"platform with zero layers", "invalid plugin platform image", func(i *v1.Index) { i.Manifests[0] = image(func(m *v1.Manifest) { m.Layers = nil }) }},
		{"platform with two layers", "invalid plugin platform image", func(i *v1.Index) {
			i.Manifests[0] = image(func(m *v1.Manifest) { m.Layers = append(m.Layers, m.Layers[0]) })
		}},
		{"executable layer over limit", "invalid plugin platform image", func(i *v1.Index) { i.Manifests[0] = image(func(m *v1.Manifest) { m.Layers[0].Size = (128 << 20) + 1 }) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idx := v1.Index{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageIndex, Manifests: append([]v1.Descriptor(nil), defaults...)}
			tc.amend(&idx)
			d := releaseTestBlob(t, store, v1.MediaTypeImageIndex, serialize(idx))
			mustRejectRelease(t, store, d, platform, tc.want)
		})
	}
	t.Run("index over limit", func(t *testing.T) {
		d := indexWith(t, store, defaults)
		d.Size = releaseMetadataLimit + 1
		mustRejectRelease(t, store, d, platform, "plugin release index is too large")
	})
	t.Run("wrong index descriptor media type", func(t *testing.T) {
		d := indexWith(t, store, defaults)
		d.MediaType = v1.MediaTypeImageManifest
		mustRejectRelease(t, store, d, platform, "must be an OCI image index")
	})
}

func mustRejectRelease(t *testing.T, store *storekit.Store, d v1.Descriptor, platform v1.Platform, want string) {
	t.Helper()
	got, err := ReadRelease(store, d, d.Digest, platform)
	if got != nil || err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("expected refusal %q; returned release: %t, error: %v", want, got != nil, err)
	}
}

func TestReleaseExecutableMemberSize(t *testing.T) {
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	for _, tc := range []struct {
		name, want string
		n          int64
	}{
		{"zero", "no valid executable member", 0},
		{"over limit", "no valid executable member", (128 << 20) + 1},
		{"truncated", "read plugin executable", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := storekit.OpenStoreDir(t.TempDir())
			var plain bytes.Buffer
			tw := tar.NewWriter(&plain)
			if err := tw.WriteHeader(&tar.Header{Name: "plugin", Typeflag: tar.TypeReg, Mode: 0755, Size: tc.n}); err != nil {
				t.Fatal(err)
			}
			// Store only the header, never allocate the advertised size.
			var compressed bytes.Buffer
			gz := gzip.NewWriter(&compressed)
			if _, err := gz.Write(plain.Bytes()); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			cfg, err := json.Marshal(v1.Image{Platform: platform, Config: v1.ImageConfig{Entrypoint: []string{"/plugin"}}})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(v1.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageManifest,
				Config: releaseTestBlob(t, store, v1.MediaTypeImageConfig, cfg), Layers: []v1.Descriptor{releaseTestBlob(t, store, v1.MediaTypeImageLayerGzip, compressed.Bytes())}})
			if err != nil {
				t.Fatal(err)
			}
			img := releaseTestBlob(t, store, v1.MediaTypeImageManifest, raw)
			img.Platform = &platform
			got, err := releaseExecutable(store, img, platform)
			if got != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q; got %v, %v", tc.want, got, err)
			}
		})
	}
}
