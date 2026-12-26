package artifactkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ociclient"
	"cuelabs.dev/go/oci/ociregistry/ociref"
	"github.com/opencharly/sdk/internal/sweeptest"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

func releaseRegistryFixture(t *testing.T, store *storekit.Store, index v1.Descriptor, drop, corrupt digest.Digest) (*httptest.Server, ociregistry.Interface, ociref.Reference, *atomic.Int64) {
	t.Helper()
	return releaseRegistryMutableFixture(t, store, func() v1.Descriptor { return index }, drop, corrupt)
}

func releaseRegistryMutableFixture(t *testing.T, store *storekit.Store, index func() v1.Descriptor, drop, corrupt digest.Digest) (*httptest.Server, ociregistry.Interface, ociref.Reference, *atomic.Int64) {
	t.Helper()
	const prefix = "/v2/test/plugin/"
	var requests atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		route, ok := strings.CutPrefix(r.URL.Path, prefix)
		kind, id, valid := strings.Cut(route, "/")
		if r.Method != http.MethodGet || !ok || !valid || (kind != "manifests" && kind != "blobs") {
			http.NotFound(w, r)
			return
		}
		if id == "v2026.1.1" && kind == "manifests" {
			id = index().Digest.String()
		}
		if id == drop.String() {
			http.NotFound(w, r)
			return
		}
		raw, err := store.ReadBlob(id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if id == corrupt.String() {
			raw[0] ^= 1
		}
		media := "application/octet-stream"
		if kind == "manifests" {
			var m struct{ MediaType string }
			if json.Unmarshal(raw, &m) == nil {
				media = m.MediaType
			}
		}
		w.Header().Set("Content-Type", media)
		w.Header().Set("Docker-Content-Digest", id)
		w.Header().Set("Content-Length", fmt.Sprint(len(raw)))
		if _, err := w.Write(raw); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "https://")
	ref, err := ociref.Parse(host + "/test/plugin:v2026.1.1")
	if err != nil {
		t.Fatal(err)
	}
	client, err := ociclient.New(host, &ociclient.Options{Transport: srv.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	return srv, client, ref, &requests
}

var fixtureTransferBudget = ReleaseTransferBudget{MaxManifests: 16, MaxBytes: 16 << 20}

func TestReadRegistryRelease(t *testing.T) {
	source := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	descs, bin, _, _, _ := publicPathFixture(t, source, platform)
	other, _, _, _, _ := publicPathFixture(t, source, v1.Platform{OS: "linux", Architecture: "arm64"})
	fixtures := slices.Concat(descs, other[:1])
	index := indexWith(t, source, fixtures)
	wrongMedia := append([]v1.Descriptor(nil), fixtures...)
	wrongMedia[0].MediaType = v1.MediaTypeImageIndex
	overSize := append([]v1.Descriptor(nil), fixtures...)
	overSize[0].Size = releaseMetadataLimit + 1
	conflict := fixtures[0]
	conflict.Size++
	for _, tc := range []struct {
		name      string
		digest    digest.Digest
		drop      digest.Digest
		corrupt   digest.Digest
		wantError string
		index     v1.Descriptor
		budget    ReleaseTransferBudget
	}{
		{name: "cold publishes the exact full graph and pinned offline opens", digest: index.Digest},
		{name: "wrong pin only reads index", digest: digest.FromString("wrong digest"), wantError: "does not match the declared release"},
		{name: "missing nonlocal platform refuses publication", digest: index.Digest, drop: other[0].Digest, wantError: "not found"},
		{name: "corrupt metadata refuses publication", digest: index.Digest, corrupt: descs[1].Digest, wantError: "digest mismatch"},
		{name: "non-manifest child", index: indexWith(t, source, wrongMedia), wantError: "unexpected release child manifest type"},
		{name: "bounded number of manifests", index: index, budget: ReleaseTransferBudget{MaxManifests: 1, MaxBytes: fixtureTransferBudget.MaxBytes}, wantError: "invalid number of release manifests"},
		{name: "bounded individual descriptor", index: indexWith(t, source, overSize), wantError: "invalid release descriptor size"},
		{name: "bounded aggregate transfer", index: index, budget: ReleaseTransferBudget{MaxManifests: fixtureTransferBudget.MaxManifests, MaxBytes: 1}, wantError: "release content exceeds fetch bound"},
		{name: "conflicting size for one digest", index: indexWith(t, source, append(append([]v1.Descriptor(nil), fixtures...), conflict)), wantError: "conflicting sizes for one release descriptor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			images, err := storekit.OpenImageStore()
			if err != nil {
				t.Fatal(err)
			}
			selected := tc.index
			if selected.Digest == "" {
				selected = index
			}
			budget := tc.budget
			if budget == (ReleaseTransferBudget{}) {
				budget = fixtureTransferBudget
			}
			srv, client, ref, requests := releaseRegistryFixture(t, source, selected, tc.drop, tc.corrupt)
			got, err := ReadRegistryRelease(t.Context(), client, images, ref, tc.digest, platform, budget)
			pin, found, lookupErr := images.Lookup(ref.String())
			if lookupErr != nil {
				t.Fatal(lookupErr)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.wantError) || found || got != nil {
					t.Fatalf("release=%v err=%v cache ref=%s", got, err, pin)
				}
				if tc.digest != "" && tc.digest != index.Digest && requests.Load() != 1 {
					t.Fatalf("wrong pin made %d requests, want the index only", requests.Load())
				}
				return
			}
			if err != nil || got == nil || !bytes.Equal(got.Executable, bin) || !found || pin != index.Digest.String() {
				t.Fatalf("release=%v err=%v cache ref=%s", got, err, pin)
			}
			left, err := images.Store().UnreferencedBlobs()
			if err != nil || len(left) != 0 {
				t.Fatalf("stored graph is not fully reachable: %v, %v", left, err)
			}
			count := requests.Load()
			if unpinned, err := ReadRegistryRelease(t.Context(), client, images, ref, "", platform, budget); err != nil || unpinned == nil || unpinned.Index != index.Digest || requests.Load() <= count {
				t.Fatalf("unpinned tag did not consult registry: %v, %v", unpinned, err)
			}
			srv.Close()
			reopened, err := storekit.OpenImageStore()
			if err != nil {
				t.Fatal(err)
			}
			offline, err := ReadRegistryRelease(t.Context(), nil, reopened, ref, tc.digest, platform, fixtureTransferBudget)
			if err != nil || offline == nil || offline.Index != index.Digest || !bytes.Equal(offline.Executable, bin) {
				t.Fatalf("offline release=%v, err=%v", offline, err)
			}
		})
	}
}

// TestASweepTakesNoRelease: a sweep that runs all the time takes no part of a release that has not its entry yet.
func TestASweepTakesNoRelease(t *testing.T) {
	source := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	descs, bin, _, _, _ := publicPathFixture(t, source, platform)
	index := indexWith(t, source, descs)
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	images, err := storekit.OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	_, client, ref, _ := releaseRegistryFixture(t, source, index, "", "")
	store := images.Store()
	stop := sweeptest.Start(t, store.UnreferencedBlobs, func(b storekit.UnreferencedBlob) error { return store.RemoveBlob(b.Digest) }, storekit.ErrInUse, storekit.ErrBusy)
	for range 10 {
		got, err := ReadRegistryRelease(t.Context(), client, images, ref, index.Digest, platform, fixtureTransferBudget)
		if err != nil || !bytes.Equal(got.Executable, bin) {
			t.Fatalf("%v, %v", got, err)
		}
		if _, err := images.Delete(index.Digest.String()); err != nil {
			t.Fatal(err)
		}
	}
	if stop() == 0 {
		t.Error("the sweep took nothing, so this test shows nothing")
	}
}

func TestReadRegistryReleaseOfflineMiss(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	images, err := storekit.OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	ref, err := ociref.Parse("registry.example/test/plugin:v2026.1.1")
	if err != nil {
		t.Fatal(err)
	}
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	got, err := ReadRegistryRelease(t.Context(), nil, images, ref, digest.FromString("uncached fixture"), platform, fixtureTransferBudget)
	if got != nil || err == nil || !strings.Contains(err.Error(), "not cached and no registry") {
		t.Fatalf("offline miss returned %v, %v", got, err)
	}
}

func TestReadRegistryReleaseReusesOnlyCurrentUnpinnedIndex(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	source := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	original, bin, _, _, _ := publicPathFixture(t, source, platform)
	first := indexWith(t, source, original)
	arm, _, _, _, _ := publicPathFixture(t, source, v1.Platform{OS: "linux", Architecture: "arm64"})
	second := indexWith(t, source, slices.Concat(original, arm[:1]))
	var current atomic.Pointer[v1.Descriptor]
	current.Store(&first)
	srv, client, ref, requests := releaseRegistryMutableFixture(t, source, func() v1.Descriptor { return *current.Load() }, "", "")
	images, err := storekit.OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	read := func(want v1.Descriptor) {
		t.Helper()
		got, err := ReadRegistryRelease(t.Context(), client, images, ref, "", platform, fixtureTransferBudget)
		if err != nil || got == nil || got.Index != want.Digest || !bytes.Equal(got.Executable, bin) {
			t.Fatalf("want %s, got %v, %v", want.Digest, got, err)
		}
		have, ok, err := images.Lookup(ref.String())
		if err != nil || !ok || have != want.Digest.String() {
			t.Fatalf("tag cache points to %q, want %s: %v", have, want.Digest, err)
		}
	}
	read(first)
	cold := requests.Load()
	if cold <= 1 {
		t.Fatalf("cold graph was not transferred: %d", cold)
	}
	read(first)
	if warm := requests.Load() - cold; warm != 1 {
		t.Errorf("warm request count=%d, want 1 tag verification", warm)
	}
	before := requests.Load()
	current.Store(&second)
	read(second)
	if requests.Load()-before <= 1 {
		t.Fatal("moved tag did not fetch its new graph")
	}
	srv.Close()
	got, err := ReadRegistryRelease(t.Context(), client, images, ref, "", platform, fixtureTransferBudget)
	if got != nil || err == nil {
		t.Fatalf("unverifiable tag reused the cache: got=%v err=%v", got, err)
	}
}
