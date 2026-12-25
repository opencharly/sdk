package storekit

// The store is served as an image registry, read-only (D-STORE-10):
//
//	GET /v2/                                the version of the API
//	GET /v2/<name>/tags/list                the keys of the entries that can be a tag
//	GET /v2/<name>/manifests/<tag|digest>   the manifest of an entry, by its key or its digest
//	GET /v2/<name>/blobs/<digest>           a blob
//
// Every other method is refused. An entry whose key cannot be a tag is served by its digest.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

// distributionTag is OCI's tag grammar; a key outside it is served by digest only.
var distributionTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)

// Registry answers the read-only subset of the OCI distribution API over ONE store.
func Registry(s *Store) http.Handler { return &registryView{store: s} }

type registryView struct{ store *Store }

func (v *registryView) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "this registry view is read-only (D-STORE-10)", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")

	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "v2" || path == "v2/" {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	rest, ok := strings.CutPrefix(path, "v2/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	// `<store>/<tail>`: the store name is the FIRST segment, so it is stripped before the verb is
	// read. Cutting the verb first turned `<store>` into the verb and every route into a 404.
	name, tail, ok := strings.Cut(rest, "/")
	if !ok || name == "" {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(tail, "tags/list") {
		v.tags(w, name)
		return
	}
	verb, ref, ok := strings.Cut(tail, "/")
	if !ok || ref == "" {
		http.NotFound(w, r)
		return
	}
	switch verb {
	case "manifests":
		v.manifest(w, ref)
	case "blobs":
		v.blob(w, ref)
	default:
		http.NotFound(w, r)
	}
}

// tags answers `<store>/tags/list` from the store's OWN index. A store with no entries is an empty
// list, never a 404: the repository exists and holds nothing.
func (v *registryView) tags(w http.ResponseWriter, storeName string) {
	entries, err := v.store.Entries()
	if err != nil {
		http.Error(w, "reading the store index: "+err.Error(), http.StatusInternalServerError)
		return
	}
	tags := make([]string, 0, len(entries))
	for _, e := range entries {
		if distributionTag.MatchString(e.Key) {
			tags = append(tags, e.Key)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": storeName, "tags": tags})
}

// manifest answers `manifests/<tag|digest>`. A tag resolves through ManifestDigest — the entry's
// manifest address — and a digest is served directly if the store holds it.
func (v *registryView) manifest(w http.ResponseWriter, ref string) {
	idx, err := v.store.readIndex()
	if err != nil {
		http.Error(w, "reading the store index: "+err.Error(), http.StatusInternalServerError)
		return
	}
	digest := ref
	if at, ok := idx.at[ref]; ok {
		digest = idx.Manifests[at].Digest
	}
	if !v.store.HasBlob(digest) {
		http.NotFound(w, nil)
		return
	}
	data, err := v.store.ReadBlob(digest)
	if err != nil {
		http.Error(w, "reading the manifest: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var manifest struct {
		MediaType string `json:"mediaType"`
	}
	if json.Unmarshal(data, &manifest) != nil || !isImageMediaType(manifest.MediaType) {
		http.NotFound(w, nil) // the blob is a file, not a manifest
		return
	}
	w.Header().Set("Content-Type", manifest.MediaType)
	w.Header().Set("Docker-Content-Digest", digest)
	_, _ = w.Write(data)
}

func (v *registryView) blob(w http.ResponseWriter, digest string) {
	if !v.store.HasBlob(digest) {
		http.NotFound(w, nil)
		return
	}
	data, err := v.store.ReadBlob(digest)
	if err != nil {
		http.Error(w, "reading the blob: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Docker-Content-Digest", digest)
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
