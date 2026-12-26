package storekit

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func registryFixture(t *testing.T) (s *Store, manifest, file, content string) {
	t.Helper()
	s = OpenStoreDir(t.TempDir())
	payload := []byte("the payload bytes")
	dgst, err := s.PutBlob(payload)
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if manifest, err = s.PutEntry(Entry{Key: "v1.0.0", MediaType: "application/vnd.oci.image.layer.v1.tar", Payload: dgst}); err != nil {
		t.Fatalf("PutEntry: %v", err)
	}
	return s, manifest, dgst, string(payload)
}

func registryDo(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

// THE ENUMERATION: these reads answer, and every mutating method is refused.
func TestRegistryServesExactlyTheFourReads(t *testing.T) {
	s, manifest, payloadDigest, payload := registryFixture(t)
	h := Registry(s)

	reads := []struct {
		name, path, want string
	}{
		{"apiversion", "/v2/", ""},
		{"tags", "/v2/registry/tags/list", "v1.0.0"},
		{"manifest-by-tag", "/v2/registry/manifests/v1.0.0", ""},
		{"manifest-by-digest", "/v2/registry/manifests/" + manifest, payloadDigest},
		{"blob", "/v2/registry/blobs/" + payloadDigest, payload},
	}
	for _, tc := range reads {
		rec := registryDo(t, h, http.MethodGet, tc.path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s (%s) = %d, want 200 — the view serves four reads and this is one of them", tc.path, tc.name, rec.Code)
		}
		if tc.want != "" && !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("GET %s (%s) body does not carry %q: %s", tc.path, tc.name, tc.want, rec.Body.String())
		}
	}

	// THE SHAPE: every mutating method refuses, and says what it does allow.
	for _, m := range []string{http.MethodPut, http.MethodDelete, http.MethodPost, http.MethodPatch} {
		rec := registryDo(t, h, m, "/v2/registry/manifests/v1.0.0")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s = %d, want 405: a write path exists in a read-only view (D-STORE-10)", m, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("%s refused with Allow=%q, want %q", m, allow, "GET, HEAD")
		}
	}
	// And an absent tag is 404, never an empty 200.
	if rec := registryDo(t, h, http.MethodGet, "/v2/registry/manifests/nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET absent tag = %d, want 404", rec.Code)
	}
	// The blob body is the store's own bytes.
	rec := registryDo(t, h, http.MethodGet, "/v2/registry/blobs/"+payloadDigest)
	if body, _ := io.ReadAll(rec.Body); string(body) != payload {
		t.Fatalf("blob body = %q, want %q", body, payload)
	}
}

// TestTheRegistryServesWhatLeavesItsTypeOut: OCI does not require the media type in a manifest or an index. A file that
// only looks a little like one is not served as one.
func TestTheRegistryServesWhatLeavesItsTypeOut(t *testing.T) {
	s := OpenStoreDir(t.TempDir())
	for content, want := range map[string]string{
		`{"schemaVersion":2,"manifests":[]}`:                      MediaTypeOCIIndex,
		`{"schemaVersion":2,"config":{"digest":"sha256:0"}}`:      mediaTypeOCIManifest,
		`{"schemaVersion":2,"config":null}`:                       "",
		`{"schemaVersion":2}`:                                     "",
		`{"manifests":[]}`:                                        "",
		`{"schemaVersion":2,"mediaType":"text/x","manifests":[]}`: "",
		`no JSON`: "",
	} {
		dgst, err := s.PutBlob([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		rec := registryDo(t, Registry(s), http.MethodGet, "/v2/x/manifests/"+dgst)
		if want == "" {
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s: %d", content, rec.Code)
			}
		} else if got := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || got != want {
			t.Errorf("%s: %d, %q, want %q", content, rec.Code, got, want)
		}
	}
}
