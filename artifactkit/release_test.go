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

func testArchive(t *testing.T, name string, b []byte) []byte {
	t.Helper()
	var output bytes.Buffer
	tw := tar.NewWriter(&output)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Typeflag: tar.TypeReg, Size: int64(len(b))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func indexWith(t *testing.T, st *storekit.Store, ds []v1.Descriptor) v1.Descriptor {
	t.Helper()
	idx := v1.Index{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageIndex, Manifests: ds}
	raw, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	return releaseTestBlob(t, st, v1.MediaTypeImageIndex, raw)
}

func publicPathFixture(t *testing.T, store *storekit.Store, platform v1.Platform) (fixtures []v1.Descriptor, bin, candy, schema, doc []byte) {
	t.Helper()
	bin = []byte("inert executable fixture")
	candy = []byte("plugin-fixture:\n  provide: {}\n")
	doc = []byte("config: {}\n")
	schema = testArchive(t, "./fixture.cue", []byte("package fixture\n#Config: {}\n"))
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := z.Write(testArchive(t, "plugin", bin)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal(v1.Image{Platform: platform, Config: v1.ImageConfig{Entrypoint: []string{"/plugin"}}})
	if err != nil {
		t.Fatal(err)
	}
	m := v1.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: v1.MediaTypeImageManifest,
		Config: releaseTestBlob(t, store, v1.MediaTypeImageConfig, cfg), Layers: []v1.Descriptor{releaseTestBlob(t, store, v1.MediaTypeImageLayerGzip, compressed.Bytes())}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	image := releaseTestBlob(t, store, v1.MediaTypeImageManifest, raw)
	image.Platform = &platform
	return []v1.Descriptor{image, releaseTestManifest(t, store, candyType, candy), releaseTestManifest(t, store, cueType, schema), releaseTestManifest(t, store, documentType, doc)}, bin, candy, schema, doc
}

func TestReadReleasePublicPath(t *testing.T) {
	store := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	fixtures, bin, candy, schema, doc := publicPathFixture(t, store, platform)
	good := indexWith(t, store, fixtures)
	r, err := ReadRelease(store, good, good.Digest, platform)
	if err != nil {
		t.Fatal(err)
	}
	if r.Index != good.Digest || !bytes.Equal(r.Executable, bin) || !bytes.Equal(r.Candy, candy) || !bytes.Equal(r.Schema, schema) || !bytes.Equal(r.Document, doc) {
		t.Fatal("wrong release payloads")
	}
	t.Run("unpinned digest", func(t *testing.T) {
		got, err := ReadRelease(store, good, "", platform)
		if err != nil || got == nil || got.Index != good.Digest {
			t.Fatalf("unpinned valid index lost identity: %v, %v", got, err)
		}
	})
	t.Run("exact platform", func(t *testing.T) {
		variant := v1.Platform{OS: "linux", Architecture: "amd64", Variant: "v2"}
		alternate := append([]v1.Descriptor(nil), fixtures...)
		alternate[0].Platform = &variant
		variantIndex := indexWith(t, store, alternate)
		for _, c := range []struct {
			name  string
			index v1.Descriptor
			want  v1.Platform
		}{
			{"variant descriptor refuses default", variantIndex, platform},
			{"default descriptor refuses explicit variant", good, variant},
			{"different OS with same architecture", good, v1.Platform{OS: "windows", Architecture: "amd64"}},
		} {
			t.Run(c.name, func(t *testing.T) {
				got, err := ReadRelease(store, c.index, c.index.Digest, c.want)
				if got != nil || err == nil || !strings.Contains(err.Error(), "no image") {
					t.Fatalf("platform match with wrong request: %v, %v", got, err)
				}
			})
		}
	})

	for _, c := range []struct {
		name, want string
		amend      func([]v1.Descriptor) []v1.Descriptor
	}{
		{"duplicate platform", "duplicate release descriptor", func(d []v1.Descriptor) []v1.Descriptor { return append(d, d[0]) }},
		{"duplicate document", "duplicate release descriptor", func(d []v1.Descriptor) []v1.Descriptor { return append(d, d[3]) }},
		{"missing candy", "has no candy", func(d []v1.Descriptor) []v1.Descriptor { return append(d[:1], d[2:]...) }},
		{"missing schema", "has no CUE module", func(d []v1.Descriptor) []v1.Descriptor { return append(d[:2], d[3:]...) }},
		{"missing document", "has no repository document", func(d []v1.Descriptor) []v1.Descriptor { return d[:3] }},
		{"invalid candy", "decode plugin candy", func(d []v1.Descriptor) []v1.Descriptor {
			d[1] = releaseTestManifest(t, store, candyType, []byte("not a mapping"))
			return d
		}},
		{"empty candy mapping", "decode plugin candy: expected a non-empty YAML mapping", func(d []v1.Descriptor) []v1.Descriptor {
			d[1] = releaseTestManifest(t, store, candyType, []byte("{}\n"))
			return d
		}},
		{"empty document mapping", "decode repository document: expected a non-empty YAML mapping", func(d []v1.Descriptor) []v1.Descriptor {
			d[3] = releaseTestManifest(t, store, documentType, []byte("{}\n"))
			return d
		}},
		{"invalid schema", "read CUE archive", func(d []v1.Descriptor) []v1.Descriptor {
			d[2] = releaseTestManifest(t, store, cueType, []byte("not a tar"))
			return d
		}},
		{"empty schema", "CUE archive has no source", func(d []v1.Descriptor) []v1.Descriptor {
			d[2] = releaseTestManifest(t, store, cueType, testArchive(t, "README", []byte("not CUE")))
			return d
		}},
		{"invalid document", "decode repository document", func(d []v1.Descriptor) []v1.Descriptor {
			d[3] = releaseTestManifest(t, store, documentType, []byte("module github.com/opencharly/plugin-fixture\n"))
			return d
		}},
		{"manifest size", "does not match its OCI descriptor", func(d []v1.Descriptor) []v1.Descriptor { d[3].Size++; return d }},
	} {
		t.Run(c.name, func(t *testing.T) {
			changed := indexWith(t, store, c.amend(append([]v1.Descriptor(nil), fixtures...)))
			r, err := ReadRelease(store, changed, changed.Digest, platform)
			if r != nil || err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("expected refusal %q, got %v, %v", c.want, r, err)
			}
		})
	}
	t.Run("CUE archive members", func(t *testing.T) {
		checkCUEArchiveMembers(t, store, platform, fixtures)
	})
	t.Run("wrong pinned digest", func(t *testing.T) {
		if r, err := ReadRelease(store, good, digest.FromString("wrong digest"), platform); r != nil || err == nil {
			t.Fatal("wrong pin accepted")
		}
	})
	t.Run("wrong platform", func(t *testing.T) {
		mustRejectRelease(t, store, good, v1.Platform{OS: "linux", Architecture: "riscv64"}, "plugin release has no image for linux/riscv64")
	})
}

func checkCUEArchiveMembers(t *testing.T, store *storekit.Store, platform v1.Platform, fixtures []v1.Descriptor) {
	t.Helper()
	const cue = "package fixture\n"
	for _, tc := range []struct {
		name, member, link, want string
		kind                     byte
	}{
		{"root regular member", ".", "", "invalid CUE archive member", tar.TypeReg},
		{"absolute path", "/extra.cue", "", "invalid CUE archive member", tar.TypeReg},
		{"parent traversal", "a/../extra.cue", "", "invalid CUE archive member", tar.TypeReg},
		{"backslash path", "dir\\extra.cue", "", "invalid CUE archive member", tar.TypeReg},
		{"normalized duplicate", "./fixture.cue", "", "duplicate CUE archive member", tar.TypeReg},
		{"symbolic link", "extra.cue", "fixture.cue", "unsupported CUE archive member", tar.TypeSymlink},
		{"hard link", "extra.cue", "fixture.cue", "unsupported CUE archive member", tar.TypeLink},
		{"zero-length CUE", "empty.cue", "", "CUE archive has no source", tar.TypeReg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw bytes.Buffer
			tw := tar.NewWriter(&raw)
			if tc.name != "zero-length CUE" {
				if err := tw.WriteHeader(&tar.Header{Name: "fixture.cue", Mode: 0644, Typeflag: tar.TypeReg, Size: int64(len(cue))}); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write([]byte(cue)); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.WriteHeader(&tar.Header{Name: tc.member, Typeflag: tc.kind, Linkname: tc.link, Mode: 0644}); err != nil {
				t.Fatal(err)
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			changed := append([]v1.Descriptor(nil), fixtures...)
			changed[2] = releaseTestManifest(t, store, cueType, raw.Bytes())
			mustRejectRelease(t, store, indexWith(t, store, changed), platform, tc.want)
		})
	}
}
