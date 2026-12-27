package storekit

// The store is served as an image registry, read-only (D-STORE-10):
//
//	GET /v2/                                the version of the API
//	GET /v2/<name>/tags/list                the keys of the entries that can be a tag
//	GET /v2/<name>/manifests/<tag|digest>   the manifest or the index of an entry, by its key, or any one by its digest
//	GET /v2/<name>/blobs/<digest>           a blob
//
// Every method but GET and HEAD is refused. An entry whose key cannot be a tag is not in the list of tags; its manifest
// is served by its digest, and by its key too.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

// distributionTag is OCI's tag grammar. Only a key that matches it is in the list of tags.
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
	// read.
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

// manifest answers `manifests/<tag|digest>`. A tag resolves to the digest of the entry's manifest, and a digest is
// served when the store has a manifest or an index of that digest.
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
	mediaType := manifestMediaType(data)
	if mediaType == "" {
		http.NotFound(w, nil) // the blob is a file, neither a manifest nor an index
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Docker-Content-Digest", digest)
	_, _ = w.Write(data)
}

// manifestMediaType is the media type of a manifest or an index, and empty for any other content. OCI lets both leave
// their media type out: then an index is what has manifests, and a manifest what has a config.
func manifestMediaType(data []byte) string {
	var is struct {
		SchemaVersion int             `json:"schemaVersion"`
		MediaType     string          `json:"mediaType"`
		Manifests     json.RawMessage `json:"manifests"`
		Config        indexDescriptor `json:"config"`
	}
	switch {
	case json.Unmarshal(data, &is) != nil:
		return ""
	case isImageMediaType(is.MediaType):
		return is.MediaType
	case is.MediaType != "" || is.SchemaVersion != 2:
		return ""
	case is.Manifests != nil:
		return MediaTypeOCIIndex
	case is.Config.Digest != "":
		return mediaTypeOCIManifest
	}
	return ""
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
