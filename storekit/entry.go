package storekit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/opencharly/spec/lock"
)

// indexLockWait bounds the wait for the store's index lock. A wait that long means a writer died
// holding it; failing loudly beats hanging a loader or a cache command forever.
const indexLockWait = 30 * time.Second

// indexLockPath is the lock that serializes the store INDEX's read-modify-write. It lives OUTSIDE the
// store tree, under the runtime root, keyed by the store name — because a store tree contains no locks
// (see store.go, which tests exactly that) — and it is a FILE lock rather than an in-process mutex
// because the store is shared across PROCESSES (the loader, the cache commands, the plugin host), so a
// mutex would serialize only the writers inside one process.
func (s *Store) indexLockPath() (string, error) {
	root, err := Dir(RootRuntime)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "store-index", filepath.Base(s.dir)+".lock"), nil
}

// entry.go — KEY-ADDRESSABLE entries: the one thing a pure content-addressed store cannot do
// by itself.
//
// A content-addressed store can always answer "is this DIGEST present". It cannot answer "is
// this KEY present", because in every cache that matters the key is NOT derivable from the
// payload:
//
//   - a built provider binary keys on its build INPUTS (module source, go.sum, toolchain,
//     platform) — two keys can share one byte-string, and one key can never be two;
//   - a schema-coupled entry keys on a components digest (config + schema + loader identity);
//   - a downloaded image keys on the SOURCE LOCATION (`sha256(url)`), deliberately, because
//     that must be computable BEFORE the artifact exists — it is what lets an unpinned rolling
//     image be reused at all.
//
// So the key is information the store does not have and must be handed. The ENTRY is where a
// key and a payload reference meet: ONE manifest blob carrying the key, the payload's media
// type, and a reference to either a single payload blob or a tree manifest.
//
// Lookup is by KEY through the store's own `index.json` — an OCI-layout index, where each
// entry is a descriptor whose tag is derived from the key and whose annotation carries the RAW
// key (`ai.opencharly.cache.key`, the same key vocabulary `spec/cache` already uses: one key
// name across every store). That is what makes a lookup ONE small index read rather than a
// directory walk, which is exactly the property a caller needs when it must decide HIT/MISS
// before it fetches anything.
//
// THE DIGEST ADDRESSES THE BYTES; THE KEY ADDRESSES THE ENTRY. Two entries may legitimately
// share blobs — the same disk image fetched from two URLs — while carrying different keys:
// sharing at the blob level IS the "cached once" mandate, and per-key identity is what a
// consumer needs on top of it. Collapsing the key into the digest would make a hit undecidable
// before the fetch, which is the one thing a URL-keyed cache must be able to do.
//
// A STORE TREE ALSO CONTAINS NO LOCKS (see store.go), and an entry is no exception: the fetch
// lock a URL-keyed cache wants belongs to the runtime/state root, never beside an entry.
// PutEntry must not tempt anyone into one.

// AnnotationCacheKey is the annotation that carries an entry's raw cache key. It is the SAME
// name `spec/cache` uses, deliberately: one key vocabulary across every store, so a reader that
// knows one store knows them all.
const AnnotationCacheKey = "ai.opencharly.cache.key"

// AnnotationRefName is the OCI index descriptor's ref-name annotation, and it is the SAME name the
// image spec and `spec/cache` use. Named rather than spelled out at each use site because there
// are four — LookupEntry's match, upsertEntry's write, upsertEntry's replace test, and the sweep's
// delete — and a vocabulary that must agree across three packages may not be four string
// literals that happen to be equal today.
const AnnotationRefName = "org.opencontainers.image.ref.name"

// AnnotationCreated dates an entry. It is the export's recency key and it is STRIPPED from a
// stored artifact payload (D-STORE-6: a payload carries no timestamp); an entry that wants to
// record its own time records it as an annotation, outside the payload's digest.
const AnnotationCreated = "org.opencontainers.image.created"

// MediaTypeStoreEntry is the media type of a store entry manifest.
const MediaTypeStoreEntry = "application/vnd.opencharly.store.entry.v1+json"

// MediaTypeOCIIndex is the media type of an OCI image index — the shape `index.json` has in a store
// tree and in an OCI archive alike, and the media type an index the store WRITES declares.
const MediaTypeOCIIndex = "application/vnd.oci.image.index.v1+json"

// Entry is one keyed cache entry: what it IS, what KEY finds it, and where its payload lives.
//
// Exactly one of Payload or Tree is set:
//   - Payload — a single content-addressed blob; its VIEW is LinkBlob(payload, path).
//   - Tree    — a tree manifest (see tree.go); its VIEW is MaterializeTree(tree, dir), because
//     a tree has no single payload digest by construction.
type Entry struct {
	// Key is the caller's cache key: the identity of the INPUTS, not of the bytes. It is
	// opaque to the store and is never derived from the payload.
	Key string `json:"key"`
	// MediaType is what the payload IS (an RFC 6838 type the consumer understands).
	MediaType string `json:"media_type"`
	// Payload is the single payload blob's digest ("" for a tree entry).
	Payload string `json:"payload,omitempty"`
	// Tree is the tree manifest's digest ("" for a single-file entry).
	Tree string `json:"tree,omitempty"`
	// Annotations is anything else the writer wants recorded — a resolved commit, an etag, a
	// submodule-completeness flag: the RESOLUTION RECORD D-STORE-5 needs, kept beside the key
	// and outside the payload's digest on purpose (a payload must not carry a timestamp).
	Annotations map[string]string `json:"annotations,omitempty"`
}

// PutEntry stores an entry and indexes it by its key. It returns the entry manifest's digest.
// A later PutEntry with the same key REPLACES the index pointer; the previous payload stays in
// the store as the content-addressed blob it is (immutable, and still reachable by digest).
func (s *Store) PutEntry(e Entry) (string, error) {
	return s.upsertEntry(e, nil)
}

// upsertEntry is PutEntry with an optional MERGE: when the key already indexes an entry, merge
// combines that entry with the new one, and the result is what gets stored. The merge runs under
// the index lock, between the read of the previous entry and the write of the new pointer —
// reading the previous entry first and calling PutEntry after would let a concurrent writer of
// the same key land between the two, and its contribution would be dropped by the replace.
func (s *Store) upsertEntry(e Entry, merge func(prev, next Entry) Entry) (string, error) {
	if err := s.validateEntry(e); err != nil {
		return "", err
	}
	// The whole read-modify-write is serialized, not just the write. writeFileAtomic makes the WRITE
	// atomic; it does nothing for the OPERATION — atomicity of a step is not atomicity of the
	// operation. Two PutEntry calls for DIFFERENT keys both read the same snapshot, each append their
	// descriptor, and the last rename silently DROPS the other's entry: a data-loss bug, not a
	// spurious error, and one that a single-key test cannot see.
	lockPath, err := s.indexLockPath()
	if err != nil {
		return "", err
	}
	release, err := lock.AcquireFileLockWithin(lockPath, true, indexLockWait)
	if err != nil {
		return "", fmt.Errorf("lock the store index: %w", err)
	}
	defer func() { _ = release() }()

	idx, err := s.readIndex()
	if err != nil {
		return "", err
	}
	tag := entryTag(e.Key)
	at := -1
	for i, d := range idx.Manifests {
		if d.Annotations[AnnotationCacheKey] == e.Key || d.Annotations[AnnotationRefName] == tag {
			at = i
			break
		}
	}
	if merge != nil && at >= 0 {
		raw, rerr := s.ReadBlob(idx.Manifests[at].Digest)
		if rerr != nil {
			return "", rerr
		}
		var prev Entry
		if uerr := json.Unmarshal(raw, &prev); uerr != nil {
			return "", fmt.Errorf("parse entry for key %q: %w", e.Key, uerr)
		}
		e = merge(prev, e)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	manifestDigest, err := s.PutBlob(raw)
	if err != nil {
		return "", err
	}
	desc := indexDescriptor{
		MediaType:   MediaTypeStoreEntry,
		Digest:      manifestDigest,
		Size:        int64(len(raw)),
		Annotations: map[string]string{AnnotationCacheKey: e.Key, AnnotationRefName: tag},
	}
	if at >= 0 {
		idx.Manifests[at] = desc
	} else {
		idx.Manifests = append(idx.Manifests, desc)
	}
	out, err := json.Marshal(idx)
	if err != nil {
		return "", err
	}
	// A store that has published an index IS an OCI image layout, and D-STORE-3 says its on-disk
	// form is exactly that — so the `oci-layout` marker is written HERE, by the one function every
	// store write goes through. Without it `NamedStores()` cannot see the store and D-STORE-7's
	// sweep has nothing to keep or evict: a store the sweep cannot discover is a store that grows
	// forever. (Measured before this: no storekit-created store carried the marker at all, so
	// every named store — buildcache's, the registry's — was invisible to `charly clean --cache`.)
	if err := s.EnsureLayout(); err != nil {
		return "", err
	}
	// Through the ONE atomic-write helper: a fixed temp path (`index.json.tmp`) let two concurrent
	// writers race exactly as two PutBlob calls did.
	if err := writeFileAtomic(s.indexPath(), out); err != nil {
		return "", err
	}
	return manifestDigest, nil
}

// validateEntry is the shape an entry must have before anything is written for it.
func (s *Store) validateEntry(e Entry) error {
	if e.Key == "" {
		return fmt.Errorf("a store entry must declare its key (the key is the INPUT identity, not the payload digest)")
	}
	if e.MediaType == "" {
		return fmt.Errorf("entry %q declares no media type: a reader must know what it holds", e.Key)
	}
	if (e.Payload == "") == (e.Tree == "") {
		return fmt.Errorf("entry %q must name exactly one of payload or tree", e.Key)
	}
	if e.Payload != "" && !s.HasBlob(e.Payload) {
		return fmt.Errorf("entry %q names payload %s, which is not in the store", e.Key, e.Payload)
	}
	if e.Tree != "" {
		if _, err := s.ReadTree(e.Tree); err != nil {
			return fmt.Errorf("entry %q names tree %s: %w", e.Key, e.Tree, err)
		}
	}
	return nil
}

// LookupEntry resolves an entry BY KEY — one index read, no payload bytes touched and no
// directory walk, which is what lets a caller decide HIT/MISS before fetching anything.
func (s *Store) LookupEntry(key string) (*Entry, bool, error) {
	idx, err := s.readIndex()
	if err != nil {
		return nil, false, err
	}
	wantTag := entryTag(key)
	for _, d := range idx.Manifests {
		if d.Annotations[AnnotationCacheKey] != key && d.Annotations[AnnotationRefName] != wantTag {
			continue
		}
		raw, err := s.ReadBlob(d.Digest)
		if err != nil {
			return nil, false, err
		}
		var e Entry
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, false, fmt.Errorf("parse entry for key %q: %w", key, err)
		}
		return &e, true, nil
	}
	return nil, false, nil
}

// ReadEntry is LookupEntry for a caller that requires the key to exist.
func (s *Store) ReadEntry(key string) (*Entry, error) {
	e, ok, err := s.LookupEntry(key)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("store %s holds no entry for key %q", s.dir, key)
	}
	return e, nil
}

// Entries lists every keyed entry in the store, sorted by key — the cache surface's inventory.
func (s *Store) Entries() ([]Entry, error) {
	idx, err := s.readIndex()
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(idx.Manifests))
	for _, d := range idx.Manifests {
		raw, err := s.ReadBlob(d.Digest)
		if err != nil {
			return nil, err
		}
		var e Entry
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, fmt.Errorf("parse entry %s: %w", d.Digest, err)
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// indexDescriptor is the subset of an OCI index descriptor this package reads and writes.
type indexDescriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	// Platform is an image descriptor's platform, and it travels here unchanged because the
	// descriptor shape is the image spec's, not this package's: an image store that dropped it
	// would lose the only thing that tells two manifests of ONE reference apart.
	Platform json.RawMessage `json:"platform,omitempty"`
}

type storeIndex struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType,omitempty"`
	Manifests     []indexDescriptor `json:"manifests"`
}

// entryTag derives the index tag from a key. The tag must satisfy the image spec's character
// set, and a key may not (a URL hash, a colon-bearing digest), so the tag is a hash of the key
// while the RAW key rides in the annotation — the tag is the index slot, the annotation is the
// identity.
func entryTag(key string) string {
	dgst, _ := DigestOf([]byte(key))
	return "k-" + strings.TrimPrefix(dgst, "sha256:")[:32]
}

func (s *Store) readIndex() (*storeIndex, error) {
	raw, err := os.ReadFile(s.indexPath())
	if err != nil {
		if os.IsNotExist(err) {
			return &storeIndex{SchemaVersion: 2, MediaType: MediaTypeOCIIndex}, nil
		}
		return nil, err
	}
	var idx storeIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse store index: %w", err)
	}
	if idx.MediaType == "" {
		idx.MediaType = MediaTypeOCIIndex
	}
	return &idx, nil
}

// ManifestDigest answers D-STORE-10's question about ONE entry: which manifest blob does the store's
// own index point at for this KEY?
//
// It is a separate reader from LookupEntry because the two answer different things. LookupEntry hands
// back the ENTRY (what the payload is); a distribution client asks for the MANIFEST ADDRESS, and a
// caller that tried to derive one from the other would be re-reading the index by hand — the second
// resolver this package exists to prevent.
//
// The `bool` is "this key has a manifest", which is NOT "no error": an absent key is a 404 to the
// caller that asked, and an unreadable index is a 500. Collapsing them is how a missing image becomes
// a silent empty answer.
func (s *Store) ManifestDigest(key string) (digest string, found bool, err error) {
	if key == "" {
		return "", false, fmt.Errorf("ManifestDigest: empty key")
	}
	idx, err := s.readIndex()
	if err != nil {
		return "", false, err
	}
	wantTag := entryTag(key)
	for _, d := range idx.Manifests {
		if d.Annotations[AnnotationCacheKey] != key && d.Annotations[AnnotationRefName] != wantTag {
			continue
		}
		return d.Digest, true, nil
	}
	return "", false, nil
}
