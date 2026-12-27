package buildcache

// The properties of a build that is stored:
//
//   - its key covers the source, go.sum, the toolchain and the platform;
//   - a second build of the same input runs no `go build`;
//   - an edit of the source builds again;
//   - the entry names the program, and the view is the same file, so its bytes are there once;
//   - no `.stamp` stands beside the view, nothing is left in staging, and the store holds an OCI layout only.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/opencharly/sdk/internal/sweeptest"
	"github.com/opencharly/sdk/storekit"
)

// testModule writes a minimal, dependency-free Go module at dir and returns its source dir. It is
// deliberately NOT a plugin SDK module: buildcache's subject is the build-and-store layer, and a
// self-contained `package main` keeps the test hermetic (no module proxy, no network) while still
// exercising a real `go build`.
func testModule(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(dir, "candy", "plugin-test")
	if err := os.MkdirAll(filepath.Join(src, "cmd", "serve"), 0o755); err != nil {
		t.Fatalf("mkdir module: %v", err)
	}
	write(t, filepath.Join(src, "go.mod"), "module example.com/plugin-test\n\ngo 1.26\n")
	write(t, filepath.Join(src, "main.go"), "package main\n\nfunc main() { println(\"v1\") }\n")
	write(t, filepath.Join(src, "cmd", "serve", "main.go"), "package main\n\nfunc main() { println(\"v1\") }\n")
	write(t, filepath.Join(src, "go.sum"), "")
	return src
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// isolate points both roots buildcache touches at temporary directories, so no test touches the store or the locks of
// the user (D-STORE-1). The cache root carries the store; the runtime root carries the build lock.
func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	t.Setenv("CHARLY_RUNTIME_DIR", t.TempDir())
}

// buildCountDir installs a PATH shim in front of the real `go` that appends one line per `go build`
// invocation, and returns the log path. It counts work, so a cache that does nothing cannot pass by exiting zero.
func buildCountDir(t *testing.T) string {
	t.Helper()
	shimDir := t.TempDir()
	logPath := filepath.Join(shimDir, "gobuilds.log")
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("locate go: %v", err)
	}
	script := fmt.Sprintf(`#!/bin/sh
for a in "$@"; do
  if [ "$a" = "build" ]; then
    echo "go build" >> %q
    break
  fi
done
exec %q "$@"
`, logPath, realGo)
	write(t, filepath.Join(shimDir, "go"), script)
	if err := os.Chmod(filepath.Join(shimDir, "go"), 0o755); err != nil {
		t.Fatalf("chmod shim: %v", err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("read %s: %v", path, err)
	}
	return len(strings.Split(strings.TrimSpace(string(data)), "\n")) - boolToInt(strings.TrimSpace(string(data)) == "")
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestKey_CoversItsInputs: the source, go.sum, the toolchain and the platform (D-STORE-4) each change the key, and the
// key has the version of what it is made of.
func TestKey_CoversItsInputs(t *testing.T) {
	dir := t.TempDir()
	src := testModule(t, dir)

	base, err := ComputeKey(t.Context(), src, "plugin-test")
	if err != nil {
		t.Fatalf("ComputeKey: %v", err)
	}
	baseStr := base.String()
	if baseStr == "" {
		t.Fatal("the key rendered as the empty string")
	}

	// An edit of the source changes the key.
	write(t, filepath.Join(src, "main.go"), "package main\n\nfunc main() { println(\"v2\") }\n")
	edited, err := ComputeKey(t.Context(), src, "plugin-test")
	if err != nil {
		t.Fatalf("ComputeKey after edit: %v", err)
	}
	if edited.String() == baseStr {
		t.Fatal("a source edit did NOT change the key — the key does not cover the module source")
	}

	// A go.sum change must rekey (D-STORE-4 names it explicitly).
	dir2 := t.TempDir()
	src2 := testModule(t, dir2)
	write(t, filepath.Join(src2, "go.sum"), "example.com/dep v1.0.0 h1:deadbeef\n")
	summed, err := ComputeKey(t.Context(), src2, "plugin-test")
	if err != nil {
		t.Fatalf("ComputeKey with go.sum: %v", err)
	}
	plain, err := ComputeKey(t.Context(), testModule(t, t.TempDir()), "plugin-test")
	if err != nil {
		t.Fatalf("ComputeKey plain: %v", err)
	}
	if summed.GoSum == plain.GoSum || summed.String() == plain.String() {
		t.Fatal("a go.sum change did NOT change the key's go_sum component")
	}

	other := base
	other.Toolchain = "go0"
	if other.String() == baseStr {
		t.Fatal("another toolchain did NOT change the key")
	}

	// A build-env change must rekey (the platform axis). Asserted on the composition rather than by
	// rebuilding, because the env is read from the process.
	k := plain
	k.BuildEnv = map[string]string{}
	for name, v := range plain.BuildEnv {
		k.BuildEnv[name] = v
	}
	k.BuildEnv["GOARCH"] += "-other" // so it is not that of the host, whichever that is
	if k.String() == plain.String() {
		t.Fatal("a GOARCH change did NOT change the key — the platform axis is not covered")
	}

	// key_version is the cache-wide invalidation lever: it participates, so bumping it rekeys
	// everything by construction. Asserted by observing the version string in the composition.
	if !slices.Contains(base.Components(), "key_version="+keyVersion) {
		t.Fatalf("the key does not carry key_version=%s, so bumping it would NOT invalidate the cache", keyVersion)
	}
}

// TestKey_ToolchainIsTheOneThatBuilds: the key has the version of the go that a build in the source directory runs, not
// that of the go the test was built with. A workspace of the caller is no input, because no build uses it.
func TestKey_ToolchainIsTheOneThatBuilds(t *testing.T) {
	src, bin := testModule(t, t.TempDir()), t.TempDir()
	write(t, filepath.Join(bin, "go"), "#!/bin/sh\n[ \"$PWD\" = \""+src+"\" ] || exit 1\n[ $1 = mod ] && echo '{}' || echo '{\"GOVERSION\": \"go9.9 '$GOWORK'\"}'\n")
	if err := os.Chmod(filepath.Join(bin, "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	key, err := ComputeKey(t.Context(), src, "plugin-test")
	if err != nil || key.Toolchain != "go9.9 off" {
		t.Fatalf("the toolchain of the key is %q, %v", key.Toolchain, err)
	}
	t.Setenv("GOWORK", filepath.Join(src, "go.work"))
	if in, err := ComputeKey(t.Context(), src, "plugin-test"); err != nil || in.String() != key.String() {
		t.Errorf("a workspace of the caller changes the key: %v", err)
	}
	write(t, filepath.Join(bin, "go"), "#!/bin/sh\necho no such go >&2; exit 1\n")
	if _, err := ComputeKey(t.Context(), src, "plugin-test"); err == nil || !strings.Contains(err.Error(), "no such go") {
		t.Errorf("a go that fails: %v", err)
	}
}

// TestBuild_HitPerformsNoBuild: a second Build of an unchanged plugin issues no `go build`, as the
// PATH shim counts them.
func TestBuild_HitPerformsNoBuild(t *testing.T) {
	isolate(t)
	logPath := buildCountDir(t)
	src := testModule(t, t.TempDir())
	req := Request{SrcDir: src, Name: "plugin-test"}

	first, err := Build(context.Background(), req)
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	if first.Hit {
		t.Fatal("the first Build reported a hit on an empty store")
	}
	if got := countLines(t, logPath); got != 1 {
		t.Fatalf("the first Build issued %d `go build` calls, want exactly 1", got)
	}

	second, err := Build(context.Background(), req)
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	if !second.Hit {
		t.Fatal("the second Build of UNCHANGED source did not hit the cache")
	}
	if got := countLines(t, logPath); got != 1 {
		t.Fatalf("the second Build issued a further `go build` (%d total) — a hit must perform NO build", got)
	}
	if second.Digest != first.Digest {
		t.Fatalf("the hit returned digest %s, want the first build's %s", second.Digest, first.Digest)
	}
	if second.ViewPath != first.ViewPath {
		t.Fatalf("the hit returned view %s, want %s", second.ViewPath, first.ViewPath)
	}
}

// TestBuild_DamagedBinaryIsBuiltAgain: a hit has read the binary, and the new build mends the file and the view.
func TestBuild_DamagedBinaryIsBuiltAgain(t *testing.T) {
	isolate(t)
	logPath := buildCountDir(t)
	req := Request{SrcDir: testModule(t, t.TempDir()), Name: "plugin-test"}
	first, err := Build(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.BlobPath(first.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(blob, 0o700), os.WriteFile(blob, []byte("no program"), 0o700)); err != nil {
		t.Fatal(err)
	}
	again, err := Build(context.Background(), req)
	if err != nil || again.Hit || countLines(t, logPath) != 2 {
		t.Fatalf("hit %v, %d builds, %v", again.Hit, countLines(t, logPath), err)
	}
	if whole, err := store.Intact(first.Digest); err != nil || !whole {
		t.Errorf("the stored binary is not mended: %v, %v", whole, err)
	}
	if same, err := storekit.SameFile(blob, again.ViewPath); err != nil || !same {
		t.Errorf("the view is not the mended file: %v, %v", same, err)
	}
}

// TestBuild_AHitHasTheMendedProgram: a hit has the program the store has now, also when the view is an earlier file or gone.
func TestBuild_AHitHasTheMendedProgram(t *testing.T) {
	isolate(t)
	req := Request{SrcDir: testModule(t, t.TempDir()), Name: "plugin-test"}
	built, err := Build(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	program, err := store.ReadBlob(built.Digest)
	if err != nil {
		t.Fatal(err)
	}
	// The view is the same file as the blob, so both are damaged. Storing the content again mends the blob alone.
	if err := errors.Join(os.Chmod(built.ViewPath, 0o700), os.WriteFile(built.ViewPath, []byte("damaged"), 0o700)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutBlob(program); err != nil {
		t.Fatal(err)
	}
	for _, spoil := range []func() error{func() error { return nil }, func() error { return os.Remove(built.ViewPath) }} {
		if err := spoil(); err != nil {
			t.Fatal(err)
		}
		again, err := Build(context.Background(), req)
		if err != nil || !again.Hit {
			t.Fatalf("hit %v, %v", again.Hit, err)
		}
		if got, err := os.ReadFile(again.ViewPath); err != nil || !bytes.Equal(got, program) {
			t.Errorf("the program has %d bytes, %v, want the %d of the store", len(got), err, len(program))
		}
	}
}

// TestBuild_ASweepTakesNoBuild: a sweep that runs all the time takes no binary that has not its entry yet.
func TestBuild_ASweepTakesNoBuild(t *testing.T) {
	isolate(t)
	req := Request{SrcDir: testModule(t, t.TempDir()), Name: "plugin-test"}
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	stop := sweeptest.Start(t, store.UnreferencedBlobs, func(b storekit.UnreferencedBlob) error { return store.RemoveBlob(b.Digest) }, storekit.ErrInUse, storekit.ErrBusy)
	for range 8 {
		res, err := Build(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.DeleteEntry(res.Key); err != nil {
			t.Fatal(err)
		}
	}
	if stop() == 0 {
		t.Error("the sweep took nothing, so this test shows nothing")
	}
}

// TestBuild_NoKeyIsAnError: a program without a key would be built on each use, and nobody would know why.
func TestBuild_NoKeyIsAnError(t *testing.T) {
	isolate(t)
	src := testModule(t, t.TempDir())
	if err := errors.Join(os.RemoveAll(filepath.Join(src, "go.sum")), os.Mkdir(filepath.Join(src, "go.sum"), 0o755)); err != nil {
		t.Fatal(err)
	}
	if got, err := Build(context.Background(), Request{SrcDir: src, Name: "example"}); err == nil || !strings.Contains(err.Error(), "the key of the build") {
		t.Errorf("a source whose key cannot be computed: %+v, %v", got, err)
	}
}

// TestBuild_MissOnChangedInput: an edit rekeys, so the next Build rebuilds.
func TestBuild_MissOnChangedInput(t *testing.T) {
	isolate(t)
	logPath := buildCountDir(t)
	src := testModule(t, t.TempDir())
	req := Request{SrcDir: src, Name: "plugin-test"}

	if _, err := Build(context.Background(), req); err != nil {
		t.Fatalf("first Build: %v", err)
	}
	before := countLines(t, logPath)

	write(t, filepath.Join(src, "main.go"), "package main\n\nfunc main() { println(\"changed\") }\n")

	res, err := Build(context.Background(), req)
	if err != nil {
		t.Fatalf("Build after edit: %v", err)
	}
	if res.Hit {
		t.Fatal("Build reported a HIT after the source was edited — a changed input must rekey and rebuild")
	}
	if got := countLines(t, logPath); got <= before {
		t.Fatalf("Build after an edit issued no further `go build` (%d total) — the cache served a stale binary", got)
	}
}

// TestBuild_TheViewIsTheStoredFile: the store holds a keyed entry naming the payload,
// the payload is content-addressed, and the view SHARES the payload's inode — so the bytes exist
// once.
func TestBuild_TheViewIsTheStoredFile(t *testing.T) {
	isolate(t)
	src := testModule(t, t.TempDir())
	req := Request{SrcDir: src, Name: "@github.com/o/r/plugin-other"}

	res, err := Build(context.Background(), req)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if res.Key == "" {
		t.Fatal("Build returned no key, so the entry cannot be addressed")
	}

	store, err := storekit.Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	entry, ok, err := store.LookupEntry(res.Key)
	if err != nil {
		t.Fatalf("LookupEntry: %v", err)
	}
	if !ok {
		t.Fatalf("no entry is addressable by the key Build returned (%q)", res.Key)
	}
	if entry.MediaType != MediaTypePluginBinary {
		t.Fatalf("entry media type = %q, want %q", entry.MediaType, MediaTypePluginBinary)
	}
	if name := entry.Annotations["ai.opencharly.plugin.name"]; name != "plugin-other" {
		t.Errorf("the entry is of the plugin %q", name)
	}
	if entry.Payload != res.Digest {
		t.Fatalf("entry payload = %q, want the built digest %q", entry.Payload, res.Digest)
	}
	// The entry's key is the identity of the INPUTS, not the digest of the payload (they are deliberately different
	// facts).
	if entry.Key == entry.Payload {
		t.Fatal("the entry's key equals its payload digest — the key addresses ENTRY identity, the digest addresses BYTES")
	}
	if !strings.HasPrefix(entry.Payload, "sha256:") {
		t.Fatalf("payload %q is not a sha256 content address", entry.Payload)
	}
	if _, err := store.ReadBlob(entry.Payload); err != nil {
		t.Fatalf("the entry's payload is not readable from the store: %v", err)
	}

	// The view IS the payload blob's bytes — the same inode, not a copy.
	blob, err := store.BlobPath(res.Digest)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := storekit.SameFile(blob, res.ViewPath)
	if err != nil {
		t.Fatalf("SameFile: %v", err)
	}
	if !shared {
		t.Fatal("the view does not share the payload blob's inode — the bytes were copied, so they do not exist once")
	}
	// And the view is executable, which is what lets the loader exec it.
	st, err := os.Stat(res.ViewPath)
	if err != nil {
		t.Fatalf("stat view: %v", err)
	}
	if st.Mode().Perm() != 0o555 {
		t.Fatalf("view %s has mode %v, want executable and read-only", res.ViewPath, st.Mode().Perm())
	}
}

// TestBuild_NoBespokeSidecars: a build leaves the view and the entry only. No `.stamp` stands beside the view,
// nothing is left in staging, and the store holds an OCI layout only.
func TestBuild_NoBespokeSidecars(t *testing.T) {
	isolate(t)
	src := testModule(t, t.TempDir())

	res, err := Build(context.Background(), Request{SrcDir: src, Name: "plugin-test"})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	// No `.stamp` beside the view: the key is the freshness answer, so no sidecar digest exists.
	if _, err := os.Stat(res.ViewPath + ".stamp"); err == nil {
		t.Fatalf("a file stands beside the view: %s.stamp", res.ViewPath)
	}
	// Nothing of the build is left either.
	staging, err := storekit.StagingRoot()
	if err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(staging); err != nil || len(left) != 0 {
		t.Fatalf("the build left %v, %v", left, err)
	}

	// The store is an OCI layout and nothing else: no lock and no view stands in it (D-STORE-3).
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	inside, err := os.ReadDir(store.Dir())
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(inside))
	for _, d := range inside {
		names = append(names, d.Name())
	}
	if want := []string{"blobs", "index.json", "oci-layout"}; !slices.Equal(names, want) {
		t.Errorf("the store has %v, want %v", names, want)
	}
}

// TestBuild_ConcurrentDistinctKeysLoseNoEntries: builds of different plugins write the index at the same time, and each
// entry is there afterwards.
func TestBuild_ConcurrentDistinctKeysLoseNoEntries(t *testing.T) {
	isolate(t)
	src := testModule(t, t.TempDir())

	// Distinct names have distinct keys and views, so each builds, and all write the index at once.
	const n = 8
	names := make([]string, 0, n)
	for i := range n {
		names = append(names, fmt.Sprintf("plugin-concurrent-%d", i))
	}

	var wg sync.WaitGroup
	errs := make([]error, n)
	res := make([]Result, n)
	start := make(chan struct{})
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start // release them together, so the writes actually overlap
			res[i], errs[i] = Build(context.Background(), Request{SrcDir: src, Name: name})
		}()
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Build for %s: %v", names[i], err)
		}
	}

	// Every one of the N distinct keys must be addressable AND visible in the inventory. A dropped
	// index append shows up here as a missing key — the data-loss signature, not an error.
	store, err := storekit.Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for i, r := range res {
		if r.Key == "" {
			t.Fatalf("%s produced no key", names[i])
		}
		if _, ok, lerr := store.LookupEntry(r.Key); lerr != nil || !ok {
			t.Fatalf("entry for %s is NOT addressable after concurrent writes (ok=%t err=%v) — an index append was lost", names[i], ok, lerr)
		}
		if _, serr := store.ReadBlob(r.Digest); serr != nil {
			t.Fatalf("payload for %s is not readable: %v", names[i], serr)
		}
	}
	entries, err := store.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	if len(entries) != n {
		t.Fatalf("the store holds %d entries after %d concurrent distinct-key builds — %d were silently LOST (the operation was not serialized)", len(entries), n, n-len(entries))
	}

	// And every published view is independently executable — no cross-talk between concurrent builds.
	for i, r := range res {
		st, serr := os.Stat(r.ViewPath)
		if serr != nil {
			t.Fatalf("view for %s missing: %v", names[i], serr)
		}
		if st.Size() == 0 || st.Mode().Perm()&0o111 == 0 {
			t.Fatalf("view for %s is unusable (size=%d mode=%v)", names[i], st.Size(), st.Mode().Perm())
		}
	}
}

// TestBuild_ConcurrentSameKeySerializes: many build one plugin at once. One builds, and the others find its program:
//
//  1. every caller gets a usable view and the same digest;
//  2. there is exactly one `go build`, as the PATH shim counts them, so a lock that serializes nothing shows up as more
//     builds.
//
// The entry comes last, so whoever finds no entry builds. A missing view is only linked again.
func TestBuild_ConcurrentSameKeySerializes(t *testing.T) {
	isolate(t)
	logPath := buildCountDir(t)
	src := testModule(t, t.TempDir())
	// ONE name → ONE key → one view path: the collision case for WRITERS.
	req := Request{SrcDir: src, Name: "plugin-same"}

	const n = 6
	var wg sync.WaitGroup
	errs := make([]error, n)
	res := make([]Result, n)
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res[i], errs[i] = Build(context.Background(), req)
		}()
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent same-key Build %d: %v", i, err)
		}
	}
	// (2) EXACTLY ONE build — the lock serialized them.
	if got := countLines(t, logPath); got != 1 {
		t.Fatalf("%d concurrent same-key builds issued %d `go build` calls, want exactly 1 — the per-key lock is not serializing publishers", n, got)
	}
	// (1) every caller got the same usable binary, not a torn state.
	for i, r := range res {
		if r.Digest != res[0].Digest {
			t.Fatalf("caller %d got digest %s, want the single published %s", i, r.Digest, res[0].Digest)
		}
		if r.Key != res[0].Key {
			t.Fatalf("caller %d got key %s, want %s", i, r.Key, res[0].Key)
		}
		if r.ViewPath != res[0].ViewPath {
			t.Fatalf("caller %d got view %s, want %s", i, r.ViewPath, res[0].ViewPath)
		}
	}
	// Exactly one build means exactly n-1 hits.
	hits := 0
	for _, r := range res {
		if r.Hit {
			hits++
		}
	}
	if hits != n-1 {
		t.Fatalf("%d of %d concurrent same-key builds reported a hit, want exactly %d (one builds, the rest reuse)", hits, n, n-1)
	}
	// The store holds exactly ONE entry for that key.
	store, err := storekit.Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	entries, err := store.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("the store holds %d entries for ONE key — concurrent same-key publishers did not converge", len(entries))
	}
	if _, serr := store.ReadBlob(entries[0].Payload); serr != nil {
		t.Fatalf("the single entry's payload is unreadable: %v", serr)
	}
}

// The key of a directory is that of its view from the store, which has no modes of its own (D-STORE-3).
func TestKey_IsTheSameForAViewOfTheSource(t *testing.T) {
	src := testModule(t, t.TempDir())
	if err := os.Chmod(filepath.Join(src, "main.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	store, view := storekit.OpenStoreDir(t.TempDir()), filepath.Join(t.TempDir(), filepath.Base(src))
	tree, err := store.PutTree(src, "application/vnd.opencharly.test.v1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storekit.RemoveView(view) })
	if err := store.MaterializeTree(tree, view); err != nil {
		t.Fatal(err)
	}
	of := map[string]string{}
	for _, dir := range []string{src, view} {
		key, err := ComputeKey(t.Context(), dir, "plugin-test")
		if err != nil {
			t.Fatal(err)
		}
		of[dir] = key.String()
	}
	if of[src] != of[view] {
		t.Errorf("the source has the key %s\nand its view %s", of[src], of[view])
	}
}

// TestKey_HasNoPlace: a worktree and a submodule have a file `.git` that names a place on the host. It is no input.
func TestKey_HasNoPlace(t *testing.T) {
	keys := make([]string, 0, 2)
	for range 2 {
		src := testModule(t, t.TempDir())
		write(t, filepath.Join(src, ".git"), "gitdir: "+src+"\n")
		key, err := ComputeKey(t.Context(), src, "plugin-test")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key.String())
	}
	if keys[0] != keys[1] {
		t.Errorf("the same source in two places has the keys %v", keys)
	}
}

// TestKey_SeesBehindALink: go compiles what a link names, so an edit there is an edit of the source. A link that leads
// to nothing, or to a file nobody may read, counts as its text.
func TestKey_SeesBehindALink(t *testing.T) {
	src, behind := testModule(t, t.TempDir()), filepath.Join(t.TempDir(), "behind.go")
	write(t, behind, "package main\n")
	shared := filepath.Join(t.TempDir(), "shared")
	seen := map[string]string{}
	look := func(what string) {
		key, err := ComputeKey(t.Context(), src, "plugin-test")
		if err != nil {
			t.Fatal(err)
		}
		if before, ok := seen[key.String()]; ok {
			t.Errorf("%s has the key of: %s", what, before)
		}
		seen[key.String()] = what
	}
	look("no link")
	link := filepath.Join(src, "linked.go")
	for _, step := range []struct {
		what string
		do   func() error
	}{
		{"a link to a file", func() error { return os.Symlink(behind, link) }},
		{"the file is edited", func() error { return os.WriteFile(behind, []byte("package main // edited\n"), 0o600) }},
		{"the file is gone", func() error { return os.Remove(behind) }},
		{"the link leads elsewhere", func() error { return errors.Join(os.Remove(link), os.Symlink("nowhere", link)) }},
		{"a link to a directory", func() error {
			return errors.Join(os.Remove(link), os.Mkdir(shared, 0o700), os.WriteFile(filepath.Join(shared, "a.go"), nil, 0o600), os.Symlink(shared, link))
		}},
		{"a file in it is edited", func() error { return os.WriteFile(filepath.Join(shared, "a.go"), []byte("package a\n"), 0o600) }},
		{"links in a circle", func() error {
			return errors.Join(os.Symlink(src, filepath.Join(shared, "back")), os.Symlink(".", filepath.Join(src, "self")), os.Symlink("..", filepath.Join(src, "up")))
		}},
		{"a file beside the source, which a link to the directory above leads to", func() error {
			return os.WriteFile(filepath.Join(filepath.Dir(src), "beside.go"), nil, 0o600)
		}},
		{"a link behind a link", func() error { return os.Symlink("..", filepath.Join(shared, "up")) }},
		{"a file that both lead to", func() error {
			return os.WriteFile(filepath.Join(filepath.Dir(shared), "far.go"), nil, 0o600)
		}},
	} {
		if err := step.do(); err != nil {
			t.Fatal(err)
		}
		look(step.what)
	}
}

// TestKey_AFileBehindALinkIsNotBesideIt: a file in a directory that a link names is another source than that file beside
// the link. The names make it the next one that is read in both.
func TestKey_AFileBehindALinkIsNotBesideIt(t *testing.T) {
	src, shared := testModule(t, t.TempDir()), t.TempDir()
	write(t, filepath.Join(shared, "z.go"), "package z\n")
	if err := os.Symlink(shared, filepath.Join(src, "r")); err != nil {
		t.Fatal(err)
	}
	behind, err := ComputeKey(t.Context(), src, "plugin-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(shared, "z.go"), filepath.Join(src, "z.go")); err != nil {
		t.Fatal(err)
	}
	beside, err := ComputeKey(t.Context(), src, "plugin-test")
	if err != nil {
		t.Fatal(err)
	}
	if behind.String() == beside.String() {
		t.Error("both have one key")
	}
}

// TestKey_SeesWhichDirectoryALinkLeadsTo, also when that directory was read before and the link outside the source changed.
func TestKey_SeesWhichDirectoryALinkLeadsTo(t *testing.T) {
	above, src := t.TempDir(), testModule(t, t.TempDir())
	write(t, filepath.Join(above, "v1", "a.go"), "package v // one\n")
	write(t, filepath.Join(above, "v2", "a.go"), "package v // two\n")
	for link, at := range map[string]string{"a": "v1", "b": "v2", "c": "cur"} {
		if err := os.Symlink(filepath.Join(above, at), filepath.Join(src, link)); err != nil {
			t.Fatal(err)
		}
	}
	keys := make([]string, 0, 2)
	for _, now := range []string{"v1", "v2"} {
		cur := filepath.Join(above, "cur")
		_ = os.Remove(cur) // there is none the first time
		if err := os.Symlink(now, cur); err != nil {
			t.Fatal(err)
		}
		key, err := ComputeKey(t.Context(), src, "plugin-test")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key.String())
	}
	if keys[0] == keys[1] {
		t.Error("the link leads to another directory, and the key is the same")
	}
}

// TestKey_SeesWhereADirectoryStands: a directory that a link leads to counts with its place in the source, because an
// embedded file has a name, and one without files counts too, so the number of a directory is that of no other.
func TestKey_SeesWhereADirectoryStands(t *testing.T) {
	src := testModule(t, t.TempDir())
	cur := filepath.Join(filepath.Dir(src), "cur")
	inside := func(name string) string { return filepath.Join(src, "data", name) }
	write(t, filepath.Join(inside("s"), "z.txt"), "z\n")
	keyWith := func(link, now string) string {
		t.Helper()
		_ = os.Remove(cur) // there is none the first time
		if err := os.Symlink(inside(now), cur); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(src, link, "z.txt")); err != nil {
			t.Fatal(err)
		}
		key, err := ComputeKey(t.Context(), src, "plugin-test")
		if err != nil {
			t.Fatal(err)
		}
		return key.String()
	}
	if err := os.Symlink("../cur", filepath.Join(src, "a")); err != nil {
		t.Fatal(err)
	}
	before := keyWith("a", "s")
	if err := os.Rename(inside("s"), inside("t")); err != nil {
		t.Fatal(err)
	}
	if keyWith("a", "t") == before {
		t.Error("the directory has another name, and the key is the same")
	}

	// The last link leads to the second directory with a file, and then to the third: as the first is gone, both are
	// the same number of directories away from the start.
	write(t, filepath.Join(inside("u"), "z.txt"), "z\n")
	if err := errors.Join(os.Remove(filepath.Join(src, "a")), os.Symlink("../cur", filepath.Join(src, "last")), os.Mkdir(inside("e"), 0o755)); err != nil {
		t.Fatal(err)
	}
	before = keyWith("last", "t")
	if err := os.Remove(inside("e")); err != nil {
		t.Fatal(err)
	}
	if keyWith("last", "u") == before {
		t.Error("the link leads to another directory, and the key is the same")
	}
}

// TestKey_AFileBehindALinkMayBeClosed: what the user cannot read ends no build that does not need it.
func TestKey_AFileBehindALinkMayBeClosed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("no mode stops root")
	}
	src, closed := testModule(t, t.TempDir()), filepath.Join(t.TempDir(), "closed")
	beside := filepath.Dir(src)
	if err := errors.Join(os.WriteFile(closed, nil, 0o000), os.Symlink(closed, filepath.Join(src, "note")), os.Symlink("..", filepath.Join(src, "up")),
		os.WriteFile(filepath.Join(beside, "file"), nil, 0o000), os.Mkdir(filepath.Join(beside, "directory"), 0o000)); err != nil {
		t.Fatal(err)
	}
	// The names of a directory with this mode can be read, and nothing else in it.
	listed := filepath.Join(src, "listed")
	if err := errors.Join(os.Mkdir(listed, 0o755), os.Symlink("x", filepath.Join(listed, "link")), os.Chmod(listed, 0o444)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(listed, 0o755) }) // so that the link can be deleted
	if _, err := ComputeKey(t.Context(), src, "plugin-test"); err != nil {
		t.Error(err)
	}
}

// TestKey_SeesWhatReplacesAModule: an edit in a directory that go.mod has in the place of a module changes the key, in
// each way go.mod may say it. What the go.mod of that module replaces does not count, also when it is not there.
func TestKey_SeesWhatReplacesAModule(t *testing.T) {
	for _, says := range []string{
		"replace example.com/lib => ../lib", "replace example.com/lib v1.0.0 => ../lib // why", "replace(\n\texample.com/lib => \"../lib\"\n)",
		"replace example.com/lib => ..", "replace example.com/lib => ../link",
	} {
		above := t.TempDir()
		lib, src := filepath.Join(above, "lib"), testModule(t, above)
		if err := os.Rename(src, filepath.Join(above, "plugin-test")); err != nil {
			t.Fatal(err)
		}
		src = filepath.Join(above, "plugin-test")
		write(t, filepath.Join(lib, "go.mod"), "module example.com/lib\n\nreplace example.com/x => ../gone\n")
		write(t, filepath.Join(lib, "lib.go"), "package lib\n")
		if err := os.Symlink("lib", filepath.Join(above, "link")); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(src, "go.mod"), "module example.com/plugin-test\n\ngo 1.26\n\n"+says+"\n")
		keys := make([]string, 0, 2)
		for _, content := range []string{"package lib // one\n", "package lib // two\n"} {
			write(t, filepath.Join(lib, "lib.go"), content)
			key, err := ComputeKey(t.Context(), src, "plugin-test")
			if err != nil {
				t.Fatalf("%s: %v", says, err)
			}
			keys = append(keys, key.String())
		}
		if keys[0] == keys[1] {
			t.Errorf("%s: an edit of the module leaves the key as it was", says)
		}
		// Where the module is the directory above, the link is one of its files, so its text counts.
		link := filepath.Join(above, "link")
		if err := errors.Join(os.Remove(link), os.Symlink(lib, link)); err != nil {
			t.Fatal(err)
		}
		if key, err := ComputeKey(t.Context(), src, "plugin-test"); err != nil || key.String() != keys[1] && says != "replace example.com/lib => .." {
			t.Errorf("%s: how the link to the module is written is in the key: %v", says, err)
		}
	}
}

// TestKey_ADirectoryWithoutAModuleIsAnError: go would build it as a part of a module above it, whose files the key does
// not have.
func TestKey_ADirectoryWithoutAModuleIsAnError(t *testing.T) {
	src := testModule(t, t.TempDir())
	if err := os.Rename(filepath.Join(src, "go.mod"), filepath.Join(filepath.Dir(src), "go.mod")); err != nil {
		t.Fatal(err)
	}
	if _, err := ComputeKey(t.Context(), src, "plugin-test"); err == nil {
		t.Error("it has a key")
	}
}

// TestKey_HasTheSettingsOfGo: a setting changes the key, from the environment and from the file of `go env -w`.
func TestKey_HasTheSettingsOfGo(t *testing.T) {
	src := testModule(t, t.TempDir())
	settings := filepath.Join(t.TempDir(), "env")
	write(t, settings, "")
	t.Setenv("GOENV", settings)
	t.Setenv("CGO_CFLAGS", "")
	key := func() string {
		key, err := ComputeKey(t.Context(), src, "plugin-test")
		if err != nil {
			t.Fatal(err)
		}
		return key.String()
	}
	before := key()
	write(t, settings, "CGO_CFLAGS=-O1\n")
	kept := key()
	t.Setenv("CGO_CFLAGS", "-O0")
	if set := key(); kept == before || set == before || set == kept {
		t.Errorf("the keys are %s, %s and %s", before, kept, set)
	}
}

// TestBuild_TheProgramNamesNoPlace: the same source in two places gives the same program (D-STORE-6).
func TestBuild_TheProgramNamesNoPlace(t *testing.T) {
	built := make([]string, 0, 2)
	for range 2 {
		isolate(t)
		res, err := Build(t.Context(), Request{SrcDir: testModule(t, t.TempDir()), Name: "plugin-test"})
		if err != nil || res.Hit {
			t.Fatalf("hit %v, %v", res.Hit, err)
		}
		built = append(built, res.Digest)
	}
	if built[0] != built[1] {
		t.Errorf("the programs are %v", built)
	}
}

// TestKey_GOFLAGSIsMechanical — the GOFLAGS axis: the rule must be a RULE, not a list.
func TestKey_GOFLAGSIsMechanical(t *testing.T) {
	// An absolute path contributes its CONTENT,
	// never its location — applied mechanically to ANY `-flag=<existing absolute path>`, not to a list of the
	// flags we happen to know. Proved by composition with an EXPLICIT environment.
	flagA, flagB := t.TempDir(), t.TempDir()
	write(t, filepath.Join(flagA, "modfile"), "module m\n")
	write(t, filepath.Join(flagB, "modfile"), "module m\n")
	composedFlags := func(goflags string) string {
		return envComponents(flagA, map[string]string{"GOFLAGS": goflags})["GOFLAGS"]
	}
	fa := composedFlags("-modfile=" + filepath.Join(flagA, "modfile") + " -trimpath")
	fb := composedFlags("-modfile=" + filepath.Join(flagB, "modfile") + " -trimpath")
	if fa != fb {
		t.Fatalf("the SAME GOFLAGS content at two paths composed differently (%q vs %q) — the key embeds a path", fa, fb)
	}
	if strings.Contains(fa, flagA) {
		t.Fatalf("the composed GOFLAGS contains a path (%q) — a machine-specific key", fa)
	}
	if !strings.Contains(fa, "-trimpath") {
		t.Fatalf("a non-path flag was dropped from the identity (%q) — GOFLAGS is an input and must be kept", fa)
	}
	// go build runs in the source directory, so a relative path is one from there.
	rel := composedFlags("-modfile=modfile")
	write(t, filepath.Join(flagA, "modfile"), "module other\n")
	if composedFlags("-modfile=modfile") == rel {
		t.Fatal("a relative path composed the same for another content")
	}
	write(t, filepath.Join(flagA, "modfile"), "module m\n")
	// A word stays that word, also when directories there have such names.
	write(t, filepath.Join(flagA, "alpha", "a.go"), "package p\n")
	write(t, filepath.Join(flagA, "beta", "a.go"), "package p\n")
	if composedFlags("-tags=alpha") == composedFlags("-tags=beta") {
		t.Fatal("two build tags composed the same")
	}
	// A flag in quotes may have spaces, and each of them counts.
	spaced := filepath.Join(flagA, "with space")
	write(t, spaced, "one")
	quoted := composedFlags("'-overlay=" + spaced + "'")
	write(t, spaced, "two")
	if composedFlags("'-overlay="+spaced+"'") == quoted || strings.Contains(quoted, flagA) {
		t.Fatalf("the content of a path with a space is not in the key: %q", quoted)
	}
	if composedFlags(`"-ldflags=-X 'main.v=a b'"`) == composedFlags(`"-ldflags=-X 'main.v=a  b'"`) || composedFlags(`"-a -b"`) == composedFlags("-a -b") {
		t.Fatal("two values that differ in their spaces composed the same")
	}
	// The rule is mechanical, so a flag nobody listed behaves the same way.
	write(t, filepath.Join(flagA, "overlay.json"), "{}\n")
	if strings.Contains(composedFlags("-overlay="+filepath.Join(flagA, "overlay.json")), flagA) {
		t.Fatal("an unlisted path-valued flag kept its path — the rule is not mechanical")
	}
	// A DIRECTORY-valued flag is the same defect one step out: `go build` accepts flags that point at
	// a directory and change the build (`-pkgdir` holds compiled packages), so a directory left
	// verbatim would re-embed a path THROUGH the rule meant to remove them. A directory contributes a
	// tree digest: the same content at two paths composes identically, and no path is in it.
	pkgA, pkgB := filepath.Join(flagA, "pkg"), filepath.Join(flagB, "pkg")
	write(t, filepath.Join(pkgA, "example.com", "dep", "dep.a"), "compiled-v1")
	write(t, filepath.Join(pkgB, "example.com", "dep", "dep.a"), "compiled-v1")
	da := composedFlags("-pkgdir=" + pkgA)
	db := composedFlags("-pkgdir=" + pkgB)
	if da != db {
		t.Fatalf("the SAME directory content at two paths composed differently (%q vs %q) — a directory path is in the key", da, db)
	}
	if strings.Contains(da, pkgA) {
		t.Fatalf("the composed GOFLAGS contains a directory path (%q)", da)
	}
	if !strings.Contains(da, "tree:") {
		t.Fatalf("a directory value did not compose to a tree identity (%q)", da)
	}
	// Different directory CONTENT must still rekey.
	write(t, filepath.Join(pkgB, "example.com", "dep", "dep.a"), "compiled-v2")
	if composedFlags("-pkgdir="+pkgA) == composedFlags("-pkgdir="+pkgB) {
		t.Fatal("DIFFERENT directory content composed identically — a real change would serve a stale binary")
	}
	// And a directory's internal STRUCTURE is part of its identity, not just its bytes.
	write(t, filepath.Join(pkgA, "extra", "x.a"), "extra")
	if composedFlags("-pkgdir="+pkgA) == da {
		t.Fatal("adding an entry to a directory did not change its tree identity — the structure is not covered")
	}
	// The THIRD axis, and the one the identity's shape can silently leave open: the NAME must not
	// participate. Identical trees under DIFFERENT basenames must compose identically — otherwise a
	// name, which is location and not content, is in the key.
	nameX, nameY := filepath.Join(t.TempDir(), "foo"), filepath.Join(t.TempDir(), "bar")
	write(t, filepath.Join(nameX, "example.com", "dep", "dep.a"), "same")
	write(t, filepath.Join(nameY, "example.com", "dep", "dep.a"), "same")
	nx, ny := composedFlags("-pkgdir="+nameX), composedFlags("-pkgdir="+nameY)
	if nx != ny {
		t.Fatalf("identical trees under DIFFERENT basenames composed differently (%q vs %q) — a NAME is in the key, which is location not content", nx, ny)
	}
	if strings.Contains(nx, "foo") || strings.Contains(nx, "bar") {
		t.Fatalf("a basename is in the composed identity (%q) — it must be diagnostics-only", nx)
	}
	// Different CONTENT at the same kind of flag must still rekey.
	write(t, filepath.Join(flagB, "modfile"), "module m\n\nrequire x v1.0.0\n")
	if composedFlags("-modfile="+filepath.Join(flagA, "modfile")) == composedFlags("-modfile="+filepath.Join(flagB, "modfile")) {
		t.Fatal("DIFFERENT modfile content composed identically — a real change would serve a stale binary")
	}
	// A path that does not exist is left verbatim, as there is no content to name, and an empty value
	// composes empty rather than inventing a component.
	missing := filepath.Join(flagA, "does-not-exist")
	if got := composedFlags("-modfile=" + missing); !strings.Contains(got, missing) {
		t.Fatalf("a non-existent path value was rewritten (%q)", got)
	}
	if composedFlags("") != "" {
		t.Fatal("an empty GOFLAGS composed to something — the component must stay empty")
	}
}
