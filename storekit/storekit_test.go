package storekit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// storekit_test.go — the roots and the store. Every assertion here is about a property of
// the one store: one root, the cache root's overrides, content-addressed
// bytes, and a view that shares the store's bytes rather than copying them.

// TestCacheRootHonoursTheCacheOverrides pins D-STORE-1's cache overrides through the re-export:
// `CHARLY_CACHE_DIR` relocates the cache root (and therefore the store) when no
// charly-only override is set, and `CHARLY_CACHE_HOME` wins when both are. The spec module pins
// the precedence itself; this arm proves the re-export reaches it.
func TestCacheRootHonoursTheCacheOverrides(t *testing.T) {
	t.Run("CHARLY_CACHE_DIR relocates it", func(t *testing.T) {
		t.Setenv("CHARLY_CACHE_HOME", "")
		t.Setenv("CHARLY_CACHE_DIR", "/tmp/explicit-charly-cache")
		assertCacheRoot(t, "/tmp/explicit-charly-cache")
	})

	t.Run("CHARLY_CACHE_HOME wins when both are set", func(t *testing.T) {
		t.Setenv("CHARLY_CACHE_DIR", "/tmp/explicit-charly-cache")
		t.Setenv("CHARLY_CACHE_HOME", "/tmp/charly-cache-home")
		assertCacheRoot(t, "/tmp/charly-cache-home")
	})
}

func assertCacheRoot(t *testing.T, wantRoot string) {
	t.Helper()
	got, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != wantRoot {
		t.Fatalf("CacheDir() = %q, want %q", got, wantRoot)
	}
	dir, err := CacheSubdir("artifacts")
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(wantRoot, "artifacts") {
		t.Fatalf("CacheSubdir = %q, want it under the overridden root", dir)
	}
}

// TestCacheRootDefaultsUnderXDGCache pins the ROOT itself: the cache belongs under
// `$XDG_CACHE_HOME/charly`, NOT under the config root.
func TestCacheRootDefaultsUnderXDGCache(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", "")
	t.Setenv("CHARLY_CACHE_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "/tmp/xdg-cache")
	got, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join("/tmp/xdg-cache", "charly") {
		t.Fatalf("CacheDir() = %q, want $XDG_CACHE_HOME/charly", got)
	}
	cfg, err := Dir(RootConfig)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(got) == cfg {
		t.Fatal("the cache root must not live under the config root")
	}
}

// TestACacheDirectoryCannotEscapeTheRoot: the name of a cache directory is one path element, so none
// stands outside the cache root.
func TestACacheDirectoryCannotEscapeTheRoot(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", "/tmp/charly-root")
	for _, bad := range []string{"", ".", "..", "a/b", "../escape"} {
		if _, err := CacheSubdir(bad); err == nil {
			t.Errorf("CacheSubdir(%q) accepted a name that is not one path element", bad)
		}
	}
}

// TestStoreIsContentAddressedAndSingleInstance: the same bytes are ONE blob; a second write is a
// no-op; and a view of it is a HARDLINK, so the bytes exist once.
func TestStoreIsContentAddressedAndSingleInstance(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("the one set of bytes")

	dgst, err := st.PutBlob(payload)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := DigestOf(payload); dgst != want {
		t.Fatalf("PutBlob digest = %q, want the content address %q", dgst, want)
	}
	if !st.HasBlob(dgst) {
		t.Fatal("HasBlob must see a blob that was just written — it is the no-second-fetch primitive")
	}
	// A second write of the same bytes adds nothing.
	if again, err := st.PutBlob(payload); err != nil || again != dgst {
		t.Fatalf("second PutBlob = %q, %v; want the same digest and no error", again, err)
	}
	blobs, err := st.Blobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(blobs) != 1 {
		t.Fatalf("store holds %d blobs after writing the same bytes twice: %v", len(blobs), blobs)
	}

	view := filepath.Join(filepath.Dir(st.Dir()), "views", "demo", "payload")
	if err := st.LinkBlob(dgst, view); err != nil {
		t.Fatalf("LinkBlob: %v", err)
	}
	blobPath, err := st.BlobPath(dgst)
	if err != nil {
		t.Fatal(err)
	}
	same, err := SameFile(blobPath, view)
	if err != nil {
		t.Fatal(err)
	}
	if !same {
		t.Fatal("the view is a COPY of the blob, not a hardlink — the bytes would exist twice")
	}
	got, err := os.ReadFile(view)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("view content = %q, want %q", got, payload)
	}

	// Each content is there once: naive file sizes exceed UNIQUE-inode sizes by
	// exactly the linked payload.
	naive, unique := treeBytes(t, filepath.Dir(st.Dir()))
	if naive-unique != int64(len(payload)) {
		t.Fatalf("naive(%d) - unique(%d) = %d, want exactly the linked payload (%d)", naive, unique, naive-unique, len(payload))
	}
}

// TestLinkBlobRefusesAMissingBlob: a view of something the store does not hold is an error, not
// an empty file — the store is the source of truth for its own contents.
func TestLinkBlobRefusesAMissingBlob(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, _ := Open()
	missing := "sha256:" + "00" + "00000000000000000000000000000000000000000000000000000000000000"
	if err := st.LinkBlob(missing, filepath.Join(filepath.Dir(st.Dir()), "views", "x")); err == nil {
		t.Fatal("LinkBlob accepted a digest the store does not hold")
	}
}

// TestReadBlobVerifiesTheContentAddress: a blob whose bytes no longer match its digest is a
// hard error — that is what makes a cache hit safe.
func TestReadBlobVerifiesTheContentAddress(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, _ := Open()
	dgst, err := st.PutBlob([]byte("honest bytes"))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := st.blobPath(dgst)
	damage(t, p, []byte("tampered bytes"))
	if _, err := st.ReadBlob(dgst); err == nil {
		t.Fatal("ReadBlob accepted bytes that do not match their content address")
	}
}

// treeBytes returns (naive total, unique total) over a tree: the naive total counts every
// file's size, the unique total counts each FILE once (by identity, not by name), so their
// difference IS the set of bytes shared through hardlinks. It uses os.SameFile rather than an
// inode field so it is portable across the CI matrix's architectures.
func treeBytes(t *testing.T, dir string) (int64, int64) {
	t.Helper()
	var naive, unique int64
	var seen []os.FileInfo
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		naive += info.Size()
		for _, s := range seen {
			if os.SameFile(s, info) {
				return nil
			}
		}
		seen = append(seen, info)
		unique += info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return naive, unique
}

// TestTreeEntryStoresADirectoryOnce: a directory payload (a BuildKit cache export, a repo
// view) is stored as per-file blobs plus one manifest blob naming the tree's OWN media type,
// and materialized as a tree of HARDLINKS — so a directory costs its bytes once, exactly like
// a single file. A tar would have doubled them.
func TestTreeEntryStoresADirectoryOnce(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "export")
	if err := os.MkdirAll(filepath.Join(src, "blobs", "sha256"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Two identical files and one different: the identical pair must be ONE blob.
	for _, f := range []struct{ path, body string }{
		{"index.json", `{"schemaVersion":2}`},
		{"blobs/sha256/aaaa", "shared payload"},
		{"blobs/sha256/bbbb", "shared payload"},
	} {
		p := filepath.Join(src, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const mediaType = "application/vnd.opencharly.buildkit-cache.v1"
	entryDigest, err := st.PutTree(src, mediaType)
	if err != nil {
		t.Fatalf("PutTree: %v", err)
	}
	entry, err := st.ReadTree(entryDigest)
	if err != nil {
		t.Fatal(err)
	}
	if entry.MediaType != mediaType {
		t.Fatalf("tree media type = %q, want %q", entry.MediaType, mediaType)
	}
	if len(entry.Files) != 3 {
		t.Fatalf("tree holds %d files, want 3", len(entry.Files))
	}
	// Three files, but only TWO distinct payloads plus the manifest: the duplicate is one blob.
	blobs, err := st.Blobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(blobs) != 3 {
		t.Fatalf("store holds %d blobs, want 3 (two payloads + the manifest): %v", len(blobs), blobs)
	}

	dest := filepath.Join(filepath.Dir(st.Dir()), "views", "cache-export")
	t.Cleanup(func() { _ = RemoveView(dest) })
	if err := st.MaterializeTree(entryDigest, dest); err != nil {
		t.Fatalf("MaterializeTree: %v", err)
	}
	for rel, want := range map[string]string{
		"index.json":        `{"schemaVersion":2}`,
		"blobs/sha256/aaaa": "shared payload",
		"blobs/sha256/bbbb": "shared payload",
	} {
		got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", rel, got, want)
		}
	}
	// The reconstructed tree shares the store's bytes.
	naive, unique := treeBytes(t, filepath.Dir(st.Dir()))
	payload := int64(len(`{"schemaVersion":2}`) + 2*len("shared payload"))
	if naive-unique != payload {
		t.Fatalf("naive(%d) - unique(%d) = %d, want exactly the tree's payload bytes (%d)", naive, unique, naive-unique, payload)
	}
}

// TestMaterializeTreeRefusesAnEscapingPath: a stored path is DATA, so a malicious or corrupt
// entry must not be able to write outside the destination.
func TestMaterializeTreeRefusesAnEscapingPath(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, _ := Open()
	evil := TreeEntry{MediaType: "application/vnd.opencharly.test.v1", Files: map[string]TreeFile{
		"../escaped": {Digest: "sha256:00", Mode: 0o644},
	}}
	raw, err := json.Marshal(evil)
	if err != nil {
		t.Fatal(err)
	}
	dgst, err := st.PutBlob(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MaterializeTree(dgst, filepath.Join(filepath.Dir(st.Dir()), "views", "x")); err == nil {
		t.Fatal("MaterializeTree accepted a path that escapes the destination")
	}
}

// TestTheStoreIsThatLayoutAndNothingElse: a store has no lock file, also while somebody stores content and after a view was made. Its
// locks are on its directories, and the file of LockKey is below the runtime root.
func TestTheStoreIsThatLayoutAndNothingElse(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	written, err := st.Writing()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = written() }()
	payload := []byte("bytes")
	dgst, err := st.PutBlob(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReadBlob(dgst); err != nil {
		t.Fatal(err)
	}
	if err := st.LinkBlob(dgst, filepath.Join(filepath.Dir(st.Dir()), "views", "v", "f")); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "tree")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	entry, err := st.PutTree(src, "application/vnd.opencharly.test.v1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = RemoveView(filepath.Join(filepath.Dir(st.Dir()), "views", "tree")) })
	if _, err := st.PutEntry(Entry{Key: "k", MediaType: "application/vnd.opencharly.test.v1", Tree: entry}); err != nil {
		t.Fatal(err)
	}
	if err := st.ViewTree(entry, filepath.Join(filepath.Dir(st.Dir()), "views", "tree")); err != nil {
		t.Fatal(err)
	}

	for dir, want := range map[string]string{"": "blobs index.json oci-layout", "blobs": "sha256"} {
		in, err := os.ReadDir(filepath.Join(st.Dir(), dir))
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(in))
		for _, at := range in {
			names = append(names, at.Name())
		}
		if has := strings.Join(names, " "); has != want {
			t.Errorf("%q of the store has %s, want %s", dir, has, want)
		}
	}
	files, err := os.ReadDir(filepath.Join(st.Dir(), "blobs", "sha256"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if ok, err := st.Intact("sha256:" + file.Name()); err != nil || !ok {
			t.Errorf("%s is no blob: %v", file.Name(), err)
		}
	}
}

// TestEntryIsKeyAddressable is the property a pure content-addressed store lacks: the KEY is
// not derivable from the payload, so it must be recorded — and a lookup by key must be an INDEX
// read, not a payload walk, because the caller has to decide HIT/MISS before it fetches
// anything. Also covers both entry shapes (a single payload and a tree) and key replacement.
func TestEntryIsKeyAddressable(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	// A MISS is answerable without any payload existing.
	if _, ok, err := st.LookupEntry("sha256(url)-first"); err != nil || ok {
		t.Fatalf("LookupEntry on an empty store = ok=%v err=%v, want a clean miss", ok, err)
	}

	// A single-file entry: the payload is the bytes; the KEY is the build inputs.
	payload, err := st.PutBlob([]byte("built binary"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutEntry(Entry{
		Key: "module+gosum+toolchain+platform", MediaType: "application/vnd.opencharly.plugin.binary.v1",
		Payload: payload, Annotations: map[string]string{"resolved": "deadbeef"},
	}); err != nil {
		t.Fatalf("PutEntry: %v", err)
	}

	got, ok, err := st.LookupEntry("module+gosum+toolchain+platform")
	if err != nil || !ok {
		t.Fatalf("LookupEntry = ok=%v err=%v, want a hit", ok, err)
	}
	if got.Payload != payload || got.MediaType == "" {
		t.Fatalf("entry = %+v, want the payload digest and a media type", got)
	}
	if got.Annotations["resolved"] != "deadbeef" {
		t.Fatalf("annotations lost: %+v", got.Annotations)
	}
	// The view of a single-file entry is a hardlink to ITS payload blob.
	view := filepath.Join(filepath.Dir(st.Dir()), "views", "bin")
	if err := st.LinkBlob(got.Payload, view); err != nil {
		t.Fatal(err)
	}
	blobPath, err := st.BlobPath(payload)
	if err != nil {
		t.Fatal(err)
	}
	if same, err := SameFile(blobPath, view); err != nil || !same {
		t.Fatalf("view is not the payload blob (same=%v err=%v)", same, err)
	}

	// A tree entry: no single payload digest by construction, so the entry names the
	// list of the tree, and a view of it is a tree of links.
	src := filepath.Join(t.TempDir(), "export")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "index.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree, err := st.PutTree(src, "application/vnd.opencharly.buildkit-cache.v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutEntry(Entry{Key: "components-digest", MediaType: "application/vnd.opencharly.buildkit-cache.v1", Tree: tree}); err != nil {
		t.Fatalf("PutEntry(tree): %v", err)
	}
	te, ok, err := st.LookupEntry("components-digest")
	if err != nil || !ok {
		t.Fatalf("tree entry lookup = ok=%v err=%v", ok, err)
	}
	if te.Tree != tree || te.Payload != "" {
		t.Fatalf("tree entry = %+v, want the tree digest and no payload", te)
	}
	t.Cleanup(func() { _ = RemoveView(filepath.Join(filepath.Dir(st.Dir()), "views", "cache")) })
	if err := st.MaterializeTree(te.Tree, filepath.Join(filepath.Dir(st.Dir()), "views", "cache")); err != nil {
		t.Fatalf("MaterializeTree: %v", err)
	}

	// Re-keying REPLACES the pointer and keeps the index single-valued.
	if _, err := st.PutEntry(Entry{Key: "components-digest", MediaType: "application/vnd.opencharly.buildkit-cache.v1", Tree: tree, Annotations: map[string]string{"refresh": "1"}}); err != nil {
		t.Fatal(err)
	}
	all, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("store holds %d entries after a re-key, want 2: %+v", len(all), all)
	}
	refreshed, err := st.ReadEntry("components-digest")
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Annotations["refresh"] != "1" {
		t.Fatalf("re-key did not replace the entry: %+v", refreshed)
	}
}

// TestPutEntryRefusesAnUnstoredPayload: an entry pointing at bytes the store does not hold is a
// dangling reference, not an entry.
func TestPutEntryRefusesAnUnstoredPayload(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, _ := Open()
	missing := "sha256:" + strings.Repeat("00", 32)
	if _, err := st.PutEntry(Entry{Key: "k", MediaType: "application/vnd.opencharly.test.v1", Payload: missing}); err == nil {
		t.Fatal("PutEntry accepted a payload the store does not hold")
	}
	// A key, a media type, and exactly one of payload and tree are required.
	if _, err := st.PutEntry(Entry{MediaType: "application/vnd.opencharly.test.v1"}); err == nil {
		t.Fatal("PutEntry accepted an entry with no key")
	}
	there, err := st.PutBlob([]byte("content"))
	if err != nil {
		t.Fatal(err)
	}
	for name, e := range map[string]Entry{
		"no media type":            {Key: "k", Payload: there},
		"neither payload nor tree": {Key: "k", MediaType: "application/vnd.opencharly.test.v1"},
		"payload and tree":         {Key: "k", MediaType: "application/vnd.opencharly.test.v1", Payload: there, Tree: there},
	} {
		if _, err := st.PutEntry(e); err == nil {
			t.Errorf("PutEntry accepted an entry with %s", name)
		}
	}
}

// TestExportedRootsAreContract: the names of the roots are those of D-STORE-1, and each resolves.
func TestExportedRootsAreContract(t *testing.T) {
	want := map[Root]string{RootConfig: "config", RootData: "data", RootCache: "cache", RootState: "state", RootRuntime: "runtime"}
	for r, name := range want {
		if string(r) != name {
			t.Errorf("Root %q has value %q, want %q", name, string(r), name)
		}
	}
	// Every root resolves, and the runtime root falls back to state rather than to /tmp when
	// XDG_RUNTIME_DIR is unset — a shared world-writable fallback would be the wrong default.
	t.Setenv("XDG_RUNTIME_DIR", "")
	rt, err := Dir(RootRuntime)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Dir(RootState)
	if err != nil {
		t.Fatal(err)
	}
	if rt != st {
		t.Fatalf("Dir(RootRuntime) = %q with no XDG_RUNTIME_DIR, want the state root %q", rt, st)
	}
	for _, r := range []Root{RootConfig, RootData, RootCache} {
		if _, err := Dir(r); err != nil {
			t.Errorf("Dir(%s): %v", r, err)
		}
	}
	if _, err := Dir("bogus"); err == nil {
		t.Error("Dir accepted an unknown root name")
	}
}

// TestConcurrentPutBlobOfTheSameBytesSucceeds: many put the same bytes at once. Each gets the digest, and the store has
// one blob.
func TestConcurrentPutBlobOfTheSameBytesSucceeds(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("the same bytes, published twice at once")
	const n = 8
	errs := make(chan error, n)
	digests := make(chan string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dgst, err := st.PutBlob(payload)
			errs <- err
			digests <- dgst
		}()
	}
	wg.Wait()
	close(errs)
	close(digests)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent PutBlob of identical bytes failed: %v", err)
		}
	}
	want, _ := DigestOf(payload)
	for dgst := range digests {
		if dgst != want {
			t.Fatalf("concurrent PutBlob returned %q, want %q", dgst, want)
		}
	}
	blobs, err := st.Blobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(blobs) != 1 {
		t.Fatalf("store holds %d blobs after %d concurrent puts of the same bytes, want 1: %v", len(blobs), n, blobs)
	}
	nothingUnfinished(t, st)
}

// TestConcurrentPutEntryOfTheSameKeySucceeds: many put one key at once. The index stays readable and has one entry.
func TestConcurrentPutEntryOfTheSameKeySucceeds(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := st.PutBlob([]byte("payload for the concurrent entry"))
	if err != nil {
		t.Fatal(err)
	}
	const n = 8
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := st.PutEntry(Entry{Key: "the-same-key", MediaType: "application/vnd.opencharly.test.v1", Payload: payload})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent PutEntry of the same key failed: %v", err)
		}
	}
	// The index is valid and has one entry for the key.
	entries, err := st.Entries()
	if err != nil {
		t.Fatalf("the store index is unreadable after the race: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("store holds %d entries for one key, want 1", len(entries))
	}
	nothingUnfinished(t, st)
}

// TestConcurrentPutEntryOfDistinctKeysKeepsEveryEntry: many put different keys at once, and no entry is lost. With one
// key alone a lost entry would not show.
func TestConcurrentPutEntryOfDistinctKeysKeepsEveryEntry(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_CACHE_DIR", root)
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	const n = 12
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload, err := st.PutBlob([]byte(fmt.Sprintf("payload %d", i)))
			if err != nil {
				errs <- err
				return
			}
			_, err = st.PutEntry(Entry{
				Key:       fmt.Sprintf("key-%d", i),
				MediaType: "application/vnd.opencharly.test.v1",
				Payload:   payload,
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent PutEntry of a distinct key failed: %v", err)
		}
	}
	entries, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != n {
		keys := make([]string, 0, len(entries))
		for _, e := range entries {
			keys = append(keys, e.Key)
		}
		sort.Strings(keys)
		t.Fatalf("store holds %d entries after %d concurrent distinct-key puts — entries were LOST: %v", len(entries), n, keys)
	}
	// And every key must be individually resolvable, not merely counted.
	for i := 0; i < n; i++ {
		if _, err := st.ReadEntry(fmt.Sprintf("key-%d", i)); err != nil {
			t.Fatalf("key-%d is missing from the index: %v", i, err)
		}
	}
}
