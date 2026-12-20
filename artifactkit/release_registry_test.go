package artifactkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ociclient"
	"cuelabs.dev/go/oci/ociregistry/ociref"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

func releaseRegistryFixture(t *testing.T, store *storekit.Store, index v1.Descriptor, drop, corrupt digest.Digest) (*httptest.Server, ociregistry.Interface, ociref.Reference, *atomic.Int64) {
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
			id = index.Digest.String()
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

func TestReadRegistryRelease(t *testing.T) {
	source := storekit.OpenStoreDir(t.TempDir())
	platform := v1.Platform{OS: "linux", Architecture: "amd64"}
	descs, bin, _, _, _ := publicPathFixture(t, source, platform)
	other, _, _, _, _ := publicPathFixture(t, source, v1.Platform{OS: "linux", Architecture: "arm64"})
	index := indexWith(t, source, append(descs, other[0]))
	for _, tc := range []struct {
		name      string
		digest    digest.Digest
		drop      digest.Digest
		corrupt   digest.Digest
		wantError string
	}{
		{name: "cold publishes the exact full graph and pinned offline opens", digest: index.Digest},
		{name: "wrong pin only reads index", digest: digest.FromString("wrong digest"), wantError: "does not match the declared release"},
		{name: "missing nonlocal platform refuses publication", digest: index.Digest, drop: other[0].Digest, wantError: "not found"},
		{name: "corrupt metadata refuses publication", digest: index.Digest, corrupt: descs[1].Digest, wantError: "digest mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			images, err := storekit.OpenImageStore()
			if err != nil {
				t.Fatal(err)
			}
			srv, client, ref, requests := releaseRegistryFixture(t, source, index, tc.drop, tc.corrupt)
			got, err := ReadRegistryRelease(t.Context(), client, images, ref, tc.digest, platform)
			pin, found, lookupErr := images.Lookup(ref.String())
			if lookupErr != nil {
				t.Fatal(lookupErr)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.wantError) || found || got != nil {
					t.Fatalf("release=%v err=%v cache ref=%s", got, err, pin)
				}
				if tc.digest != index.Digest && requests.Load() != 1 {
					t.Fatalf("wrong pin made %d requests, want the index only", requests.Load())
				}
				return
			}
			if err != nil || got == nil || !bytes.Equal(got.Executable, bin) || !found || pin != index.Digest.String() {
				t.Fatalf("release=%v err=%v cache ref=%s", got, err, pin)
			}
			left, err := storekit.OpenStoreDir(images.Dir()).UnreferencedBlobs()
			if err != nil || len(left) != 0 {
				t.Fatalf("stored graph is not fully reachable: %v, %v", left, err)
			}
			srv.Close()
			reopened, err := storekit.OpenImageStore()
			if err != nil {
				t.Fatal(err)
			}
			offline, err := ReadRegistryRelease(t.Context(), nil, reopened, ref, tc.digest, platform)
			if err != nil || offline == nil || offline.Index != index.Digest || !bytes.Equal(offline.Executable, bin) {
				t.Fatalf("offline release=%v, err=%v", offline, err)
			}
		})
	}
}
