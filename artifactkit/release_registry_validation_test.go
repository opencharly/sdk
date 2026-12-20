package artifactkit

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"cuelabs.dev/go/oci/ociregistry/ociref"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

func TestReadRegistryReleaseValidatesRequestBeforeNetwork(t *testing.T) {
	source := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	descs, _, _, _, _ := publicPathFixture(t, source, platform)
	index := indexWith(t, source, descs)
	_, client, ref, requests := releaseRegistryFixture(t, source, index, "", "")
	for _, tc := range []struct {
		name      string
		budget    ReleaseTransferBudget
		ref       ociref.Reference
		pin       digest.Digest
		noStore   bool
		wantError string
	}{
		{name: "zero manifests", budget: ReleaseTransferBudget{MaxBytes: 1}, ref: ref, wantError: "positive release transfer budget"},
		{name: "negative manifests", budget: ReleaseTransferBudget{MaxManifests: -1, MaxBytes: 1}, ref: ref, wantError: "positive release transfer budget"},
		{name: "zero bytes", budget: ReleaseTransferBudget{MaxManifests: 1}, ref: ref, wantError: "positive release transfer budget"},
		{name: "negative bytes", budget: ReleaseTransferBudget{MaxManifests: 1, MaxBytes: -1}, ref: ref, wantError: "positive release transfer budget"},
		{name: "no store", budget: fixtureTransferBudget, ref: ref, noStore: true, wantError: "tagged registry release and image store"},
		{name: "no host", budget: fixtureTransferBudget, ref: ociref.Reference{Repository: ref.Repository, Tag: ref.Tag}, wantError: "tagged registry release and image store"},
		{name: "no repository", budget: fixtureTransferBudget, ref: ociref.Reference{Host: ref.Host, Tag: ref.Tag}, wantError: "tagged registry release and image store"},
		{name: "no tag", budget: fixtureTransferBudget, ref: ociref.Reference{Host: ref.Host, Repository: ref.Repository}, wantError: "tagged registry release and image store"},
		{name: "digest appended to tag", budget: fixtureTransferBudget, ref: ociref.Reference{Host: ref.Host, Repository: ref.Repository, Tag: ref.Tag, Digest: index.Digest}, wantError: "tagged registry release and image store"},
		{name: "malformed tag", budget: fixtureTransferBudget, ref: ociref.Reference{Host: ref.Host, Repository: ref.Repository, Tag: "bad/tag"}, wantError: "invalid"},
		{name: "invalid expected digest", budget: fixtureTransferBudget, ref: ref, pin: "sha256:not-a-digest", wantError: "invalid checksum digest length"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			var images *storekit.ImageStore
			if !tc.noStore {
				var err error
				images, err = storekit.OpenImageStore()
				if err != nil {
					t.Fatal(err)
				}
			}
			before := requests.Load()
			got, err := ReadRegistryRelease(t.Context(), client, images, tc.ref, tc.pin, platform, tc.budget)
			if got != nil || err == nil || !strings.Contains(err.Error(), tc.wantError) || requests.Load() != before {
				t.Fatalf("invalid release request: release=%v error=%v network reads=%d", got, err, requests.Load()-before)
			}
		})
	}
}

func TestReadRegistryReleasePublishedPinWithMissingData(t *testing.T) {
	source := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	descs, _, _, _, _ := publicPathFixture(t, source, platform)
	index := indexWith(t, source, descs)
	for _, tc := range []struct {
		name string
		blob digest.Digest
	}{{"missing index", index.Digest}, {"missing child manifest", descs[1].Digest}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			images, err := storekit.OpenImageStore()
			if err != nil {
				t.Fatal(err)
			}
			_, client, ref, requests := releaseRegistryFixture(t, source, index, "", "")
			got, err := ReadRegistryRelease(t.Context(), client, images, ref, index.Digest, platform, fixtureTransferBudget)
			if err != nil || got == nil || got.Index != index.Digest {
				t.Fatalf("could not publish release: %v, %v", got, err)
			}
			st := storekit.OpenStoreDir(images.Dir())
			path, err := st.BlobPath(tc.blob.String())
			if err != nil {
				t.Fatal(err)
			}
			// Simulate external loss: the public removal API correctly refuses
			// to delete a blob reachable from this disposable store's ref.
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			before := requests.Load()
			got, err = ReadRegistryRelease(t.Context(), client, images, ref, index.Digest, platform, fixtureTransferBudget)
			if got != nil || !errors.Is(err, fs.ErrNotExist) || requests.Load() != before {
				t.Fatalf("missing published blob: release=%v error=%v network reads=%d", got, err, requests.Load()-before)
			}
		})
	}
}
