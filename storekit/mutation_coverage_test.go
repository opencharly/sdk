package storekit

// mutation_coverage_test.go — the store arms whose mutations must be made OBSERVABLE, each driven
// into the exact branch the mutant changes and asserted against the original term's value.
//
// The standard is codified in /charly-internals:go-quality, "Mutation coverage — a kill requires
// the test's inputs to reach the mutated term"; the artifactkit selector tests are its first
// instance. Every test below drives the store into the exact branch (or past the
// exact comparison) the mutant changes, and asserts a value only the ORIGINAL term produces.
// Error paths are forced with real filesystem state — a frozen directory, a destination that is
// a directory, a destination that is an existing file, a corrupt blob, an index with no media
// type — never by asserting a branch the inputs cannot reach.

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newMutationRoot isolates the cache and runtime roots for one test, so the store index's lock
// (which lives outside the store tree) cannot collide between tests.
func newMutationRoot(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
}

// TestPutEntryReportsAnIndexItCannotPublish kills entry.go:200:53 — upsertEntry's
// `writeFileAtomic(indexPath(), out)` failure. The store remains READABLE (index and marker
// exist) while the directory refuses a new file, so the ONLY write that fails is the index's own
// atomic publish.
func TestPutEntryReportsAnIndexItCannotPublish(t *testing.T) {
	newMutationRoot(t)
	st, err := OpenStore("artifacts")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(st.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	payload, err := st.PutBlob([]byte("payload the entry will name"))
	if err != nil {
		t.Fatal(err)
	}
	// A readable index and an existing layout marker mean the earlier stages of upsertEntry
	// (readIndex, PutBlob, EnsureLayout) all succeed.
	if err := os.WriteFile(st.indexPath(), []byte(`{"schemaVersion":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.Dir(), LayoutFile), []byte(layoutMarker), 0o644); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses the read-only directory this mutation needs")
	}
	if err := os.Chmod(st.Dir(), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(st.Dir(), 0o755) })

	if _, err := st.PutEntry(Entry{Key: "k", MediaType: "application/vnd.opencharly.test.v1", Payload: payload}); err == nil {
		t.Fatal("PutEntry reported success although the store index could not be published")
	}
}

// TestEntriesSortsByKey kills entry.go:283:58's CONDITIONALS_NEGATION: keys written in reverse
// order must come back ascending. The flipped comparator (`>=`) sorts them descending.
func TestEntriesSortsByKey(t *testing.T) {
	newMutationRoot(t)
	st, err := OpenStore("artifacts")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := st.PutBlob([]byte("payload for the sort"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"zulu", "mike", "alpha"} {
		if _, err := st.PutEntry(Entry{Key: key, MediaType: "application/vnd.opencharly.test.v1", Payload: payload}); err != nil {
			t.Fatalf("PutEntry(%q): %v", key, err)
		}
	}
	entries, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(entries))
	for _, e := range entries {
		got = append(got, e.Key)
	}
	if strings.Join(got, ",") != "alpha,mike,zulu" {
		t.Fatalf("Entries() keys = %v, want [alpha mike zulu] in ascending key order", got)
	}
}

// TestEntriesKeepsEqualKeysInIndexOrder kills entry.go:283:58's CONDITIONALS_BOUNDARY: the
// comparator is `<`, not `<=`. Two index descriptors whose entries carry the SAME key differ only
// in index order, so `<=` returns true for the equal pair and sort.Slice swaps them, while `<`
// leaves them in write order.
func TestEntriesKeepsEqualKeysInIndexOrder(t *testing.T) {
	newMutationRoot(t)
	st, err := OpenStore("artifacts")
	if err != nil {
		t.Fatal(err)
	}
	firstPayload, err := st.PutBlob([]byte("first equal-key payload"))
	if err != nil {
		t.Fatal(err)
	}
	secondPayload, err := st.PutBlob([]byte("second equal-key payload"))
	if err != nil {
		t.Fatal(err)
	}
	firstRaw, err := json.Marshal(Entry{Key: "same-key", MediaType: "application/vnd.opencharly.test.first", Payload: firstPayload})
	if err != nil {
		t.Fatal(err)
	}
	secondRaw, err := json.Marshal(Entry{Key: "same-key", MediaType: "application/vnd.opencharly.test.second", Payload: secondPayload})
	if err != nil {
		t.Fatal(err)
	}
	firstDigest, err := st.PutBlob(firstRaw)
	if err != nil {
		t.Fatal(err)
	}
	secondDigest, err := st.PutBlob(secondRaw)
	if err != nil {
		t.Fatal(err)
	}
	// A hand-built index is the only way to hold two descriptors for one key: PutEntry replaces.
	// The store's reader must still answer deterministically.
	raw, err := json.Marshal(&storeIndex{
		SchemaVersion: 2,
		MediaType:     MediaTypeOCIIndex,
		Manifests: []indexDescriptor{
			{MediaType: MediaTypeStoreEntry, Digest: firstDigest},
			{MediaType: MediaTypeStoreEntry, Digest: secondDigest},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(st.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.indexPath(), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("Entries() returned %d entries, want 2", len(entries))
	}
	if entries[0].MediaType != "application/vnd.opencharly.test.first" || entries[1].MediaType != "application/vnd.opencharly.test.second" {
		t.Fatalf("Entries() = [%q %q], want index order [first second] for equal keys", entries[0].MediaType, entries[1].MediaType)
	}
}

// TestReadIndexDefaultsOnlyAnAbsentMediaType kills entry.go:326:19: readIndex fills in the OCI
// index media type only when the index declares NONE. A declared type must survive the
// read-modify-write that PutEntry performs.
func TestReadIndexDefaultsOnlyAnAbsentMediaType(t *testing.T) {
	newMutationRoot(t)
	st, err := OpenStore("artifacts")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := st.PutBlob([]byte("payload for the media-type index"))
	if err != nil {
		t.Fatal(err)
	}
	writeIndex := func(data string) {
		t.Helper()
		if err := os.MkdirAll(st.Dir(), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(st.indexPath(), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	storedMediaType := func() string {
		t.Helper()
		raw, err := os.ReadFile(st.indexPath())
		if err != nil {
			t.Fatal(err)
		}
		var idx storeIndex
		if err := json.Unmarshal(raw, &idx); err != nil {
			t.Fatal(err)
		}
		return idx.MediaType
	}

	const declared = "application/vnd.opencharly.test+json"
	writeIndex(`{"schemaVersion":2,"mediaType":"` + declared + `","manifests":[]}`)
	if _, err := st.PutEntry(Entry{Key: "keeps-declared", MediaType: "application/vnd.opencharly.test.v1", Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if got := storedMediaType(); got != declared {
		t.Fatalf("stored index media type = %q, want the declared %q (only an ABSENT one is defaulted)", got, declared)
	}

	writeIndex(`{"schemaVersion":2,"manifests":[]}`)
	if _, err := st.PutEntry(Entry{Key: "defaults-absent", MediaType: "application/vnd.opencharly.test.v1", Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if got := storedMediaType(); got != MediaTypeOCIIndex {
		t.Fatalf("stored index media type = %q, want the default %q for an index that declares none", got, MediaTypeOCIIndex)
	}
}

// TestImageStoreHasReportsAnUnreadableIndex kills images.go:162:9: Has must surface the resolver's
// error rather than answering a clean "not held" from an index it could not parse.
func TestImageStoreHasReportsAnUnreadableIndex(t *testing.T) {
	newMutationRoot(t)
	store, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir(), indexFile), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Has("ghcr.io/opencharly/broken:2026.296.1200"); err == nil {
		t.Fatal("Has reported a clean answer from a store index that cannot be parsed")
	}
}

// TestImageStoreResolvesTheNewestEntryAndTheLaterOnATie kills images.go:193:11 (`best == nil`):
// an entry later in index order but OLDER by build time must not displace the newest one, and on
// an equal build time the later write wins (the documented tie-break).
func TestImageStoreResolvesTheNewestEntryAndTheLaterOnATie(t *testing.T) {
	newMutationRoot(t)
	store, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := store.store.PutBlob([]byte("artifact payload shared by every entry"))
	if err != nil {
		t.Fatal(err)
	}
	put := func(ref, key, created string) {
		t.Helper()
		if _, err := store.store.PutEntry(Entry{
			Key:       key,
			MediaType: MediaTypeOCIIndex,
			Payload:   payload,
			Annotations: map[string]string{
				AnnotationImageName:       ref,
				AnnotationImageReferences: ref,
				AnnotationCreated:         created,
			},
		}); err != nil {
			t.Fatalf("PutEntry(%q): %v", key, err)
		}
	}

	const ref = "ghcr.io/opencharly/order:2026.296.1200"
	put(ref, "digest-newer", "2026-02-01T00:00:00Z")
	put(ref, "digest-older", "2026-01-01T00:00:00Z")
	got, ok, err := store.Lookup(ref)
	if err != nil || !ok {
		t.Fatalf("Lookup(%q) = (_, %v, %v)", ref, ok, err)
	}
	if got != "digest-newer" {
		t.Fatalf("Lookup(%q) = %q, want the NEWER entry despite the older one being later in index order", ref, got)
	}

	const tieRef = "ghcr.io/opencharly/order:2026.296.1201"
	put(tieRef, "tie-first", "2026-03-01T00:00:00Z")
	put(tieRef, "tie-second", "2026-03-01T00:00:00Z")
	got, ok, err = store.Lookup(tieRef)
	if err != nil || !ok {
		t.Fatalf("Lookup(%q) = (_, %v, %v)", tieRef, ok, err)
	}
	if got != "tie-second" {
		t.Fatalf("Lookup(%q) = %q, want the LATER write on an equal build time", tieRef, got)
	}
}

// writeImageArchiveWithIndex writes an OCI archive whose index.json is exactly idx. The shared
// helper pins one index shape; the created-time and media-type arms need to vary it.
func writeImageArchiveWithIndex(t *testing.T, path string, idx *storeIndex, blobs [][]byte) string {
	t.Helper()
	indexJSON, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path) // #nosec G304 — a test path this file chose.
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	type member struct {
		name string
		data []byte
	}
	members := make([]member, 0, 2+len(blobs))
	members = append(members, member{LayoutFile, []byte(layoutMarker)}, member{indexFile, indexJSON})
	for _, b := range blobs {
		members = append(members, member{blobMember(t, b), b})
	}
	for _, m := range members {
		if err := tarFile(tw, m.name, bytes.NewReader(m.data), int64(len(m.data))); err != nil {
			t.Fatalf("write %s: %v", m.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestImageStoreRecordedCreatedTimeComesFromTheExportOrTheClock kills two terms:
//   - images.go:344:59 (exportCreated returns the first NON-EMPTY created annotation), and
//   - images.go:297:13 (Add falls back to the clock only when the export carries none).
func TestImageStoreRecordedCreatedTimeComesFromTheExportOrTheClock(t *testing.T) {
	newMutationRoot(t)
	store, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	createdOf := func(ref string) string {
		t.Helper()
		entries, err := store.store.Entries()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Annotations[AnnotationImageName] == ref {
				return e.Annotations[AnnotationCreated]
			}
		}
		t.Fatalf("no store entry names %q", ref)
		return ""
	}

	// The FIRST manifest carries no created annotation and the SECOND does: the export's time is
	// the second's, which a scan that stops at an empty value would turn into the clock.
	const exported = "2026-03-01T12:34:56Z"
	const ref = "ghcr.io/opencharly/created:2026.296.1200"
	parts := newImageParts(t, "layer-created")
	index := &storeIndex{
		SchemaVersion: 2,
		MediaType:     MediaTypeOCIIndex,
		Manifests: []indexDescriptor{
			{MediaType: mediaTypeOCIManifest, Digest: parts.digest, Size: int64(len(parts.manifest)),
				Annotations: map[string]string{AnnotationImageName: ref, AnnotationRefName: "2026.296.1200"}},
			{MediaType: mediaTypeOCIManifest, Digest: parts.digest, Size: int64(len(parts.manifest)),
				Annotations: map[string]string{AnnotationImageName: ref, AnnotationRefName: "2026.296.1200", AnnotationCreated: exported}},
		},
	}
	path := writeImageArchiveWithIndex(t, filepath.Join(t.TempDir(), "created.tar"), index,
		[][]byte{parts.manifest, parts.config, parts.layer})
	if _, err := store.Add(path, ref); err != nil {
		t.Fatalf("Add(%q): %v", ref, err)
	}
	if got := createdOf(ref); got != exported {
		t.Fatalf("entry created = %q, want the export's %q", got, exported)
	}

	// No created annotation anywhere: the store records the moment it learned of the artifact.
	const clockRef = "ghcr.io/opencharly/created:2026.296.1201"
	clockParts := newImageParts(t, "layer-no-created")
	clockIndex := &storeIndex{
		SchemaVersion: 2,
		MediaType:     MediaTypeOCIIndex,
		Manifests: []indexDescriptor{
			{MediaType: mediaTypeOCIManifest, Digest: clockParts.digest, Size: int64(len(clockParts.manifest)),
				Annotations: map[string]string{AnnotationImageName: clockRef, AnnotationRefName: "2026.296.1201"}},
		},
	}
	before := time.Now().Add(-time.Minute)
	clockPath := writeImageArchiveWithIndex(t, filepath.Join(t.TempDir(), "no-created.tar"), clockIndex,
		[][]byte{clockParts.manifest, clockParts.config, clockParts.layer})
	if _, err := store.Add(clockPath, clockRef); err != nil {
		t.Fatalf("Add(%q): %v", clockRef, err)
	}
	created := createdOf(clockRef)
	parsed, err := time.Parse(time.RFC3339, created)
	if err != nil {
		t.Fatalf("entry created = %q, want an RFC3339 fallback timestamp: %v", created, err)
	}
	if parsed.Before(before) || parsed.After(time.Now().Add(time.Minute)) {
		t.Fatalf("entry created = %q, want the moment the store learned of the artifact", created)
	}
}

// TestImageStorePreservesTheArchiveMediaType kills images.go:354:19 (indexMediaType returns a
// DECLARED media type) and images.go:485:19 (archiveIndex defaults only an ABSENT one). A
// docker-list archive is a real non-default type, so the mutant's substitution with the OCI index
// default is observable both in the entry and in the archive it serves.
func TestImageStorePreservesTheArchiveMediaType(t *testing.T) {
	newMutationRoot(t)
	store, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	const ref = "ghcr.io/opencharly/media:2026.296.1200"
	parts := newImageParts(t, "layer-media-type")
	index := &storeIndex{
		SchemaVersion: 2,
		MediaType:     mediaTypeDockerList,
		Manifests: []indexDescriptor{
			{MediaType: mediaTypeOCIManifest, Digest: parts.digest, Size: int64(len(parts.manifest)),
				Annotations: map[string]string{AnnotationImageName: ref, AnnotationRefName: "2026.296.1200"}},
		},
	}
	path := writeImageArchiveWithIndex(t, filepath.Join(t.TempDir(), "media.tar"), index,
		[][]byte{parts.manifest, parts.config, parts.layer})
	if _, err := store.Add(path, ref); err != nil {
		t.Fatalf("Add(%q): %v", ref, err)
	}

	entries, err := store.store.Entries()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Annotations[AnnotationImageName] != ref {
			continue
		}
		found = true
		if e.MediaType != mediaTypeDockerList {
			t.Fatalf("entry media type = %q, want the archive's declared %q", e.MediaType, mediaTypeDockerList)
		}
	}
	if !found {
		t.Fatalf("no store entry names %q", ref)
	}

	archivePath, err := store.Archive(ref)
	if err != nil {
		t.Fatalf("Archive(%q): %v", ref, err)
	}
	t.Cleanup(func() { _ = os.Remove(archivePath) })
	served, err := readArchiveIndex(archivePath)
	if err != nil {
		t.Fatalf("read the archive index: %v", err)
	}
	if served.MediaType != mediaTypeDockerList {
		t.Fatalf("archive index media type = %q, want the stored %q", served.MediaType, mediaTypeDockerList)
	}
}

// TestImageStoreStripsOnlyTheNamingAnnotations kills images.go:374:23: the empty-map collapse
// must fire only when NOTHING ELSE is left. A descriptor carrying one custom annotation keeps it;
// the flipped condition would nil the whole map and drop it.
func TestImageStoreStripsOnlyTheNamingAnnotations(t *testing.T) {
	newMutationRoot(t)
	store, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	const ref = "ghcr.io/opencharly/annotations:2026.296.1200"
	const customKey, customValue = "ai.opencharly.test.custom", "keep-me"
	parts := newImageParts(t, "layer-annotations")
	index := &storeIndex{
		SchemaVersion: 2,
		MediaType:     MediaTypeOCIIndex,
		Manifests: []indexDescriptor{
			{MediaType: mediaTypeOCIManifest, Digest: parts.digest, Size: int64(len(parts.manifest)),
				Annotations: map[string]string{
					AnnotationImageName: ref,
					AnnotationRefName:   "2026.296.1200",
					AnnotationCreated:   "2026-03-01T00:00:00Z",
					customKey:           customValue,
				}},
		},
	}
	path := writeImageArchiveWithIndex(t, filepath.Join(t.TempDir(), "annotations.tar"), index,
		[][]byte{parts.manifest, parts.config, parts.layer})
	if _, err := store.Add(path, ref); err != nil {
		t.Fatalf("Add(%q): %v", ref, err)
	}

	entries, err := store.store.Entries()
	if err != nil {
		t.Fatal(err)
	}
	var entry *Entry
	for i := range entries {
		if entries[i].Annotations[AnnotationImageName] == ref {
			entry = &entries[i]
		}
	}
	if entry == nil {
		t.Fatalf("no store entry names %q", ref)
	}
	raw, err := store.store.ReadBlob(entry.Payload)
	if err != nil {
		t.Fatalf("read the stored payload: %v", err)
	}
	var stored storeIndex
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Manifests) != 1 {
		t.Fatalf("stored index carries %d manifests, want 1", len(stored.Manifests))
	}
	if got := stored.Manifests[0].Annotations[customKey]; got != customValue {
		t.Fatalf("stored annotation %q = %q, want %q (only naming annotations are stripped)", customKey, got, customValue)
	}
	for _, banned := range []string{AnnotationImageName, AnnotationRefName, AnnotationCreated} {
		if _, present := stored.Manifests[0].Annotations[banned]; present {
			t.Fatalf("stored payload carries the stripped annotation %q", banned)
		}
	}
}

// TestImageStoreArchiveReportsABrokenEmbeddedIndex kills images.go:516:11: an error from the
// image-graph walk inside blobsOf must abort the archive. The entry's embedded index carries a
// descriptor with no digest, which walkImageGraph refuses; a swallowed error would let the
// archive be written without the blobs it claims to carry.
func TestImageStoreArchiveReportsABrokenEmbeddedIndex(t *testing.T) {
	newMutationRoot(t)
	store, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	const ref = "ghcr.io/opencharly/broken:2026.296.1200"
	payload, err := json.Marshal(&storeIndex{
		SchemaVersion: 2,
		MediaType:     MediaTypeOCIIndex,
		Manifests:     []indexDescriptor{{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := store.store.PutBlob(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.store.PutEntry(Entry{
		Key:       digest,
		MediaType: MediaTypeOCIIndex,
		Payload:   digest,
		Annotations: map[string]string{
			AnnotationImageName:       ref,
			AnnotationImageReferences: ref,
			AnnotationCreated:         "2026-03-01T00:00:00Z",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteArchive(ref, io.Discard); err == nil {
		t.Fatal("WriteArchive succeeded although the image graph could not be walked")
	}
}

// TestReachableBlobsReportsABrokenImageGraph kills gc.go:107:13 and images.go:686:75 / 706:75:
// every level of walkImage's error propagation must abort reachability. Swallowing any one of
// them makes a sweep believe the broken graph is live and safe to keep.
func TestReachableBlobsReportsABrokenImageGraph(t *testing.T) {
	indexWithDigestlessChild, err := json.Marshal(&storeIndex{
		SchemaVersion: 2,
		MediaType:     MediaTypeOCIIndex,
		Manifests:     []indexDescriptor{{MediaType: mediaTypeOCIManifest}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		mediaType string
		payload   []byte
	}{
		{"an unparseable image index aborts the walk of the entry", MediaTypeOCIIndex, []byte("{not json")},
		{"a digestless child manifest aborts the index walk", MediaTypeOCIIndex, indexWithDigestlessChild},
		// The config names a digest of an opaque (non-image) type, so it is visited and never
		// read: the ONLY failure is the digestless layer below it.
		{"a digestless layer aborts the manifest walk", mediaTypeOCIManifest,
			[]byte(`{"config":{"digest":"sha256:0000000000000000000000000000000000000000000000000000000000000000","mediaType":"application/vnd.opencharly.test.opaque"},"layers":[{"digest":"","mediaType":"application/vnd.oci.image.manifest.v1+json"}]}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			newMutationRoot(t)
			st, err := OpenStore("artifacts")
			if err != nil {
				t.Fatal(err)
			}
			digest, err := st.PutBlob(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.PutEntry(Entry{Key: "broken-graph", MediaType: tc.mediaType, Payload: digest}); err != nil {
				t.Fatal(err)
			}
			if _, err := st.ReachableBlobs(); err == nil {
				t.Fatal("ReachableBlobs reported success although the image graph could not be walked")
			}
		})
	}
}

// TestRegistryReportsStoreReadFailures covers the four registry.go error branches (97:44,
// 114:44, 126:46, 142:37) that no test reached. Each is forced with corrupt on-disk state, so
// the handler answers 500 rather than a silent empty success.
func TestRegistryReportsStoreReadFailures(t *testing.T) {
	newMutationRoot(t)

	t.Run("tags cannot read the index", func(t *testing.T) {
		dir := t.TempDir()
		st := OpenStoreDir(dir)
		if err := os.WriteFile(filepath.Join(dir, indexFile), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		if rec := registryDo(t, Registry(st), http.MethodGet, "/v2/registry/tags/list"); rec.Code != http.StatusInternalServerError {
			t.Fatalf("GET tags/list over a corrupt index = %d, want 500", rec.Code)
		}
	})

	t.Run("manifest cannot read the index", func(t *testing.T) {
		dir := t.TempDir()
		st := OpenStoreDir(dir)
		if err := os.WriteFile(filepath.Join(dir, indexFile), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		if rec := registryDo(t, Registry(st), http.MethodGet, "/v2/registry/manifests/v1.0.0"); rec.Code != http.StatusInternalServerError {
			t.Fatalf("GET manifests over a corrupt index = %d, want 500", rec.Code)
		}
	})

	t.Run("manifest cannot read its blob", func(t *testing.T) {
		st, err := OpenStore("artifacts-manifest")
		if err != nil {
			t.Fatal(err)
		}
		payload, err := st.PutBlob([]byte("the payload bytes"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.PutEntry(Entry{Key: "v1.0.0", MediaType: "application/vnd.oci.image.layer.v1.tar", Payload: payload}); err != nil {
			t.Fatal(err)
		}
		idx, err := st.readIndex()
		if err != nil {
			t.Fatal(err)
		}
		entryBlob, err := st.blobPath(idx.Manifests[0].Digest)
		if err != nil {
			t.Fatal(err)
		}
		// The index still names the digest, but the bytes no longer match it.
		if err := os.WriteFile(entryBlob, []byte("corrupt entry manifest"), 0o644); err != nil {
			t.Fatal(err)
		}
		if rec := registryDo(t, Registry(st), http.MethodGet, "/v2/registry/manifests/v1.0.0"); rec.Code != http.StatusInternalServerError {
			t.Fatalf("GET a manifest whose blob is corrupt = %d, want 500", rec.Code)
		}
	})

	t.Run("blob cannot read its bytes", func(t *testing.T) {
		st, err := OpenStore("artifacts-blob")
		if err != nil {
			t.Fatal(err)
		}
		digest, err := st.PutBlob([]byte("the payload bytes"))
		if err != nil {
			t.Fatal(err)
		}
		blob, err := st.blobPath(digest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(blob, []byte("corrupt payload"), 0o644); err != nil {
			t.Fatal(err)
		}
		if rec := registryDo(t, Registry(st), http.MethodGet, "/v2/registry/blobs/"+digest); rec.Code != http.StatusInternalServerError {
			t.Fatalf("GET a blob whose bytes are corrupt = %d, want 500", rec.Code)
		}
	})
}

// TestPutBlobReportsAFailedRename kills store.go:156:38: a rename that cannot replace its
// destination must be an error, never a silent success. The destination is an existing directory,
// which os.Rename refuses.
func TestPutBlobReportsAFailedRename(t *testing.T) {
	newMutationRoot(t)
	st, err := OpenStore("artifacts")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("a blob whose destination is a directory")
	digest, err := DigestOf(data)
	if err != nil {
		t.Fatal(err)
	}
	dest, err := st.blobPath(digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutBlob(data); err == nil {
		t.Fatal("PutBlob reported success although its rename could not replace a directory")
	}
}

// TestLinkBlobReplacesAnExistingView kills store.go:274:33: a successful removal of the stale
// destination must be FOLLOWED by the link, not mistaken for a reason to return early. The
// destination is an existing regular file, so os.Remove succeeds.
func TestLinkBlobReplacesAnExistingView(t *testing.T) {
	newMutationRoot(t)
	st, err := OpenStore("artifacts")
	if err != nil {
		t.Fatal(err)
	}
	digest, err := st.PutBlob([]byte("blob bytes the view must share"))
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(st.Dir(), "views", "bin")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, []byte("stale view"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.LinkBlob(digest, dest); err != nil {
		t.Fatalf("LinkBlob over an existing view: %v", err)
	}
	blobPath, err := st.blobPath(digest)
	if err != nil {
		t.Fatal(err)
	}
	same, err := SameFile(blobPath, dest)
	if err != nil {
		t.Fatalf("the view was not materialized after the stale destination was removed: %v", err)
	}
	if !same {
		t.Fatal("the replaced view is not a hardlink to the store's blob")
	}
}
