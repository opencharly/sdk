package artifactkit

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	"github.com/opencontainers/image-spec/specs-go/v1"
)

func releaseTestBlob(t *testing.T, st *storekit.Store, media string, b []byte) v1.Descriptor {
	t.Helper()
	id, err := st.PutBlob(b)
	if err != nil {
		t.Fatal(err)
	}
	return v1.Descriptor{MediaType: media, Size: int64(len(b)), Digest: digest.Digest(id)}
}
func releaseTestManifest(t *testing.T, st *storekit.Store, kind string, b []byte) v1.Descriptor {
	t.Helper()
	m := v1.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageManifest, ArtifactType: kind,
		Config: releaseTestBlob(t, st, v1.MediaTypeEmptyJSON, []byte("{}")),
		Layers: []v1.Descriptor{releaseTestBlob(t, st, "application/yaml", b)}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	d := releaseTestBlob(t, st, v1.MediaTypeImageManifest, raw)
	d.ArtifactType = kind
	return d
}
func releaseTestIndex(t *testing.T, st *storekit.Store, doc []byte) v1.Descriptor {
	t.Helper()
	platform := releaseTestManifest(t, st, "", []byte("not executed"))
	platform.Platform = &v1.Platform{OS: "linux", Architecture: "amd64"}
	i := v1.Index{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageIndex,
		Manifests: []v1.Descriptor{platform, releaseTestManifest(t, st, candyType, doc), releaseTestManifest(t, st, cueType, doc), releaseTestManifest(t, st, documentType, doc)}}
	b, err := json.Marshal(i)
	if err != nil {
		t.Fatal(err)
	}
	return releaseTestBlob(t, st, v1.MediaTypeImageIndex, b)
}
func TestSelectReleaseIndexAndVerifyDocument(t *testing.T) {
	st := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	good := []byte("plugin-fixture:\n  provide: {}\n")
	d := releaseTestIndex(t, st, good)
	selection, err := selectReleaseIndex(st, d, d.Digest, platform)
	if err != nil {
		t.Fatal(err)
	}
	if selection.Index != d.Digest {
		t.Fatal("did not preserve release identity")
	}
	b, err := releaseDocument(st, selection.Document)
	if err != nil || string(b) != string(good) {
		t.Fatalf("document bytes %q, err=%v", b, err)
	}
	if _, err := selectReleaseIndex(st, d, digest.FromString("wrong index"), platform); err == nil {
		t.Fatal("wrong pin accepted")
	}
	if _, err := selectReleaseIndex(st, d, d.Digest, v1.Platform{OS: "linux", Architecture: "riscv64"}); err == nil || !strings.Contains(err.Error(), "linux/riscv64") {
		t.Fatalf("expected named unsupported platform: %v", err)
	}
	wrong := releaseTestIndex(t, st, []byte("module github.com/opencharly/plugin-fixture\n"))
	selection, err = selectReleaseIndex(st, wrong, wrong.Digest, platform)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := releaseDocument(st, selection.Document); err == nil {
		t.Fatal("correctly addressed go.mod accepted as YAML")
	}
}
