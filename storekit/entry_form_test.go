package storekit

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func stored(t *testing.T, s *Store, content string) string {
	t.Helper()
	dgst, err := s.PutBlob([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return dgst
}

func put(t *testing.T, s *Store, e Entry) string {
	t.Helper()
	manifest, err := s.PutEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

// TestTheStoreIsOneDirectoryOfTheCache: Open and OpenImageStore give the same store (D-STORE-3), below the root the user
// sets (D-STORE-1).
func TestTheStoreIsOneDirectoryOfTheCache(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_HOME", root)
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	images, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "store"); s.Dir() != want || images.Store().Dir() != want {
		t.Errorf("the store is %s, that of the images %s, want %s", s.Dir(), images.Store().Dir(), want)
	}
}

// TestAnEntryIsAnImageManifest: the layers are the files, those of a tree after its list, the config is the record with the key and the time, and
// the index names the entry by its key (D-STORE-3, D-STORE-6).
func TestAnEntryIsAnImageManifest(t *testing.T) {
	s := OpenStoreDir(t.TempDir())
	src := t.TempDir()
	for name, content := range map[string]string{"a": "same", "b": "same", "c": "other"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := s.PutTree(src, testTree)
	if err != nil {
		t.Fatal(err)
	}
	file := stored(t, s, "one file")
	for _, c := range []struct {
		entry  Entry
		layers []string
	}{
		{Entry{Key: "k/file:1", MediaType: "text/plain", Payload: file, Annotations: map[string]string{AnnotationCreated: "2026-01-01T00:00:00Z"}}, []string{file}},
		{Entry{Key: "k/tree:1", MediaType: testTree, Tree: tree}, []string{tree, stored(t, s, "other"), stored(t, s, "same")}},
	} {
		dgst := put(t, s, c.entry)
		idx, err := s.readIndex()
		if err != nil {
			t.Fatal(err)
		}
		d := idx.Manifests[idx.at[c.entry.Key]]
		if d.Digest != dgst || d.MediaType != mediaTypeOCIManifest || d.Annotations[AnnotationRefName] != c.entry.Key {
			t.Errorf("%s: the index has %+v", c.entry.Key, d)
		}
		var m entryManifest
		if err := s.readJSON(dgst, &m); err != nil {
			t.Fatal(err)
		}
		layers := make([]string, 0, len(m.Layers))
		for _, l := range m.Layers {
			layers = append(layers, l.Digest)
			if raw, err := s.ReadBlob(l.Digest); err != nil || int64(len(raw)) != l.Size {
				t.Errorf("%s: the layer %s has %d bytes, says %d, %v", c.entry.Key, l.Digest, len(raw), l.Size, err)
			}
		}
		slices.Sort(layers[1:])
		slices.Sort(c.layers[1:])
		if !slices.Equal(layers, c.layers) || m.SchemaVersion != 2 || m.MediaType != mediaTypeOCIManifest || m.ArtifactType != c.entry.MediaType {
			t.Errorf("%s: the manifest is %+v, want the layers %v", c.entry.Key, m, c.layers)
		}
		var record entryRecord
		if err := s.readJSON(m.Config.Digest, &record); err != nil {
			t.Fatal(err)
		}
		if m.Config.MediaType != MediaTypeRecord || record.Key != c.entry.Key || record.Annotations[AnnotationCreated] != c.entry.Annotations[AnnotationCreated] {
			t.Errorf("%s: the record is %+v in %+v", c.entry.Key, record, m.Config)
		}
		got, err := s.ReadEntry(c.entry.Key)
		if err != nil || got.Key != c.entry.Key || got.MediaType != c.entry.MediaType || got.Payload != c.entry.Payload || got.Tree != c.entry.Tree {
			t.Errorf("read back %+v, %v, want %+v", got, err, c.entry)
		}
	}
	if left, err := s.UnreferencedBlobs(); err != nil || len(left) != 0 {
		t.Errorf("a sweep would take %v, %v", left, err)
	}
}

// TestAnImageIsItsOwnEntry: an image has a manifest already, so the index names that one.
func TestAnImageIsItsOwnEntry(t *testing.T) {
	s := OpenStoreDir(t.TempDir())
	config, layer := stored(t, s, "{}"), stored(t, s, "layer")
	manifest := stored(t, s, `{"schemaVersion":2,"mediaType":"`+mediaTypeOCIManifest+`","config":{"digest":"`+config+`"},"layers":[{"digest":"`+layer+`"}]}`)
	if got := put(t, s, Entry{Key: "image", MediaType: mediaTypeOCIManifest, Payload: manifest}); got != manifest {
		t.Errorf("the entry has the manifest %s, want the image's own %s", got, manifest)
	}
	e, err := s.ReadEntry("image")
	if err != nil || e.Payload != manifest || e.MediaType != mediaTypeOCIManifest || len(e.Annotations) != 0 {
		t.Errorf("read back %+v, %v", e, err)
	}
	if left, err := s.UnreferencedBlobs(); err != nil || len(left) != 0 {
		t.Errorf("a sweep would take %v, %v", left, err)
	}
	if _, err := s.PutEntry(Entry{Key: "image", MediaType: mediaTypeOCIManifest, Payload: manifest, Annotations: map[string]string{AnnotationCreated: "now"}}); err == nil {
		t.Error("a time was recorded for an image, whose manifest has no place for it")
	}
}

// TestAnEntryNeedsItsFiles: an entry never names a file that is not there, and a refused one leaves the key as it was.
func TestAnEntryNeedsItsFiles(t *testing.T) {
	s := OpenStoreDir(t.TempDir())
	before := put(t, s, Entry{Key: "k", MediaType: "text/plain", Payload: stored(t, s, "before")})
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("gone"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree, err := s.PutTree(src, testTree)
	if err != nil {
		t.Fatal(err)
	}
	gone := stored(t, s, "gone")
	if err := s.RemoveBlob(gone); err != nil {
		t.Fatal(err)
	}
	for _, e := range []Entry{{Key: "k", MediaType: "text/plain", Payload: gone}, {Key: "k", MediaType: testTree, Tree: tree}} {
		if _, err := s.PutEntry(e); err == nil || !strings.Contains(err.Error(), gone+" is not in the store") {
			t.Errorf("%+v: %v, want a refusal that names the file", e, err)
		}
	}
	idx, err := s.readIndex()
	if err != nil || len(idx.Manifests) != 1 || idx.Manifests[0].Digest != before {
		t.Errorf("the index has %+v, %v, want the entry from before", idx.Manifests, err)
	}
}

// TestTheIndexIsReadAgainWhenItIsAnotherOne: what another process stores is found, whether it replaces the index or
// writes into it, and a damaged index is an error every time.
func TestTheIndexIsReadAgainWhenItIsAnotherOne(t *testing.T) {
	s := OpenStoreDir(t.TempDir())
	put(t, s, Entry{Key: "a", MediaType: "text/plain", Payload: stored(t, s, "a")})
	first, err := s.readIndex()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.readIndex(); err != nil || again != first {
		t.Errorf("the same index was read again: %v", err)
	}
	raw, err := json.Marshal(storeIndex{SchemaVersion: 2, Manifests: []indexDescriptor{{Digest: first.Manifests[0].Digest, Annotations: map[string]string{AnnotationRefName: "b"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, write := range map[string]func([]byte) error{
		"replaced": func(b []byte) error { return s.replaceFile(s.indexPath(), b) },
		"written":  func(b []byte) error { return os.WriteFile(s.indexPath(), b, 0o644) },
	} {
		if err := write([]byte("{damaged")); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, _, err := s.LookupEntry("b"); err == nil {
				t.Errorf("%s: a damaged index is no error", name)
			}
		}
		if err := write(raw); err != nil {
			t.Fatal(err)
		}
		if idx, err := s.readIndex(); err != nil || len(idx.at) != 1 || idx.Manifests[idx.at["b"]].key() != "b" {
			t.Errorf("%s: the index is %+v, %v", name, idx, err)
		}
	}
}

// TestTheRegistryServesManifests: what the registry calls a manifest is one, with its own media type, and a file of
// an entry is served as a blob alone (D-STORE-10).
func TestTheRegistryServesManifests(t *testing.T) {
	s := OpenStoreDir(t.TempDir())
	file := stored(t, s, "file")
	manifest := put(t, s, Entry{Key: "one", MediaType: "text/plain", Payload: file})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		Registry(s).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	for _, ref := range []string{"one", manifest} {
		w := get("/v2/x/manifests/" + ref)
		var m entryManifest
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != http.StatusOK || w.Header().Get("Content-Type") != m.MediaType || w.Header().Get("Docker-Content-Digest") != manifest || len(m.Layers) != 1 {
			t.Errorf("%s: %d %v %s, %v", ref, w.Code, w.Header(), w.Body, err)
		}
	}
	for path, want := range map[string]int{"/v2/x/manifests/" + file: 404, "/v2/x/manifests/two": 404, "/v2/x/blobs/" + file: 200} {
		if got := get(path).Code; got != want {
			t.Errorf("%s: %d, want %d", path, got, want)
		}
	}
}

// TestARefreshChangesNoEntry: asking again for what a name means makes a new manifest and changes no manifest that is there,
// also when the answer is the same. Another key with the same content keeps its own time (D-STORE-3, D-STORE-6).
func TestARefreshChangesNoEntry(t *testing.T) {
	s := OpenStoreDir(t.TempDir())
	asked := func(key, content, at string) string {
		return put(t, s, Entry{Key: key, MediaType: "text/plain", Payload: stored(t, s, content), Annotations: map[string]string{AnnotationCreated: at}})
	}
	first, other := asked("r:main", "rev", "2026-01-01T00:00:00Z"), asked("r:v1", "rev", "2026-02-02T00:00:00Z")
	before, err := s.ReadBlob(first)
	if err != nil {
		t.Fatal(err)
	}
	second := asked("r:main", "rev", "2026-03-03T00:00:00Z")
	if after, err := s.ReadBlob(first); err != nil || !slices.Equal(after, before) || first == second {
		t.Errorf("the refresh made %s of %s and changed it: %s, %v", second, first, after, err)
	}
	var old, renewed entryManifest
	if err := errors.Join(s.readJSON(first, &old), s.readJSON(second, &renewed)); err != nil {
		t.Fatal(err)
	}
	if old.Layers[0].Digest != renewed.Layers[0].Digest || old.Config.Digest == renewed.Config.Digest {
		t.Errorf("the content went from %v to %v and the record from %s to %s", old.Layers, renewed.Layers, old.Config.Digest, renewed.Config.Digest)
	}
	for key, want := range map[string][2]string{"r:main": {second, "2026-03-03T00:00:00Z"}, "r:v1": {other, "2026-02-02T00:00:00Z"}} {
		idx, err := s.readIndex()
		if err != nil {
			t.Fatal(err)
		}
		e, err := s.ReadEntry(key)
		if err != nil || idx.Manifests[idx.at[key]].Digest != want[0] || e.Annotations[AnnotationCreated] != want[1] {
			t.Errorf("%s is %+v, %v, want %v", key, e, err, want)
		}
	}
}

// A process that uses a store for long has only the newest index open, however often the index was replaced.
func TestOnlyTheNewestIndexIsOpen(t *testing.T) {
	s := newTestStore(t)
	dgst, err := s.PutBlob([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if _, err := s.PutEntry(Entry{Key: fmt.Sprint("k/", i), MediaType: MediaTypeRecord, Payload: dgst}); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.LookupEntry("k/0"); err != nil || !ok {
			t.Fatalf("lookup: %v, %v", ok, err)
		}
	}
	files, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skipf("SKIP: the open files of a process are not listed here: %v", err)
	}
	open := 0
	for _, f := range files {
		if at, err := os.Readlink(filepath.Join("/proc/self/fd", f.Name())); err == nil && strings.HasPrefix(at, filepath.Join(s.Dir(), indexFile)) {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("%d files of the index are open, want 1", open)
	}
}
