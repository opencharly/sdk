package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/opencharly/sdk/internal/sweeptest"
	"github.com/opencharly/sdk/storekit"
)

// upstream serves one file as a mirror does, with ranges and conditional requests, and notes what it was asked.
type upstream struct {
	*httptest.Server
	mu      sync.Mutex
	content []byte
	etag    string
	changed time.Time
	// cut ends the next answer after that many bytes, as a lost connection does.
	cut  int
	asks []string
	sent int
}

func serve(t *testing.T, content string) *upstream {
	u := &upstream{content: []byte(content), etag: `"one"`}
	u.Server = httptest.NewServer(http.HandlerFunc(u.answer))
	t.Cleanup(u.Close)
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	t.Setenv("CHARLY_RUNTIME_DIR", t.TempDir())
	return u
}

func (u *upstream) answer(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.asks = append(u.asks, strings.TrimSpace(r.Header.Get("Range")+" "+r.Header.Get("If-None-Match")+r.Header.Get("If-Modified-Since")))
	if u.etag != "" {
		w.Header().Set("ETag", u.etag)
	}
	if u.cut > 0 {
		w.Header().Set("Content-Length", fmt.Sprint(len(u.content)))
		_, _ = w.Write(u.content[:u.cut])
		u.cut = 0
		return
	}
	counted := &counter{ResponseWriter: w}
	http.ServeContent(counted, r, "", u.changed, strings.NewReader(string(u.content)))
	u.sent += counted.n
}

type counter struct {
	http.ResponseWriter
	n int
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.n += n
	return n, err
}

func (u *upstream) get(t *testing.T, req Request) (string, error) {
	t.Helper()
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	if req.URL == "" {
		req.URL = u.URL + "/disk.qcow2"
	}
	dgst, err := Get(context.Background(), store, req)
	if err != nil {
		return "", err
	}
	data, err := store.ReadBlob(dgst)
	return string(data), err
}

func (u *upstream) want(t *testing.T, req Request, content string, asks ...string) {
	t.Helper()
	got, err := u.get(t, req)
	if err != nil || got != content {
		t.Errorf("got %q, %v, want %q", got, err, content)
	}
	if !slices.Equal(u.asks, asks) {
		t.Errorf("the server was asked %q, want %q", u.asks, asks)
	}
	u.asks = nil
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func staged(t *testing.T) []string {
	t.Helper()
	dir, err := storekit.StagingRoot()
	if err != nil {
		t.Fatal(err)
	}
	left, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

func TestAFileWithoutADigestIsAskedForAgainOnlyOnARefresh(t *testing.T) {
	u := serve(t, "one")
	u.want(t, Request{}, "one", "")
	u.content, u.etag = []byte("two"), `"two"`
	u.want(t, Request{}, "one")
	u.want(t, Request{Refresh: true}, "two", `"one"`)
	u.want(t, Request{}, "two")
	if left := staged(t); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestARefreshOfAnUnchangedFileTransfersNothing(t *testing.T) {
	for name, set := range map[string]func(*upstream) string{
		"by its tag": func(u *upstream) string { return u.etag },
		"by its time": func(u *upstream) string {
			u.etag, u.changed = "", time.Unix(1e9, 0)
			return u.changed.UTC().Format(http.TimeFormat)
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := serve(t, "one")
			known := set(u)
			u.want(t, Request{}, "one", "")
			before := u.sent
			u.want(t, Request{Refresh: true}, "one", known)
			// And the validator is still known after it.
			u.want(t, Request{Refresh: true}, "one", known)
			if u.sent != before {
				t.Errorf("%d bytes were sent again", u.sent-before)
			}
		})
	}
}

func TestAPinnedFileIsNeverAskedForAgain(t *testing.T) {
	u := serve(t, "one")
	u.want(t, Request{SHA256: sha("one")}, "one", "")
	u.want(t, Request{SHA256: strings.ToUpper(sha("one")), Refresh: true}, "one")
	// Another address with the same content has it as well, and an entry of its own keeps it.
	other := u.URL + "/mirror"
	u.want(t, Request{URL: other, SHA256: sha("one")}, "one")
	u.want(t, Request{URL: other}, "one")
	// Another digest at the same address is another file.
	u.content, u.etag = []byte("two"), `"two"`
	u.want(t, Request{SHA256: sha("two")}, "two", "")
}

func TestAFileWithAnotherDigestIsRefusedAndLeavesNothing(t *testing.T) {
	u := serve(t, "one")
	if _, err := u.get(t, Request{SHA256: sha("two")}); err == nil || !strings.Contains(err.Error(), sha("two")) {
		t.Errorf("error %v", err)
	}
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := store.Blobs()
	if err != nil || len(blobs) != 0 {
		t.Errorf("the store has %v, %v", blobs, err)
	}
	if left := staged(t); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestALostConnectionIsContinued(t *testing.T) {
	u := serve(t, "0123456789")
	u.cut = 4
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("half a file was taken for the whole")
	}
	u.asks, u.sent = nil, 0
	u.want(t, Request{}, "0123456789", "bytes=4-")
	if u.sent != 6 {
		t.Errorf("%d bytes were sent, want the 6 missing", u.sent)
	}
}

func TestAFileThatChangedMeanwhileIsNotContinued(t *testing.T) {
	u := serve(t, "0123456789")
	u.cut = 4
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("half a file was taken for the whole")
	}
	u.content, u.etag, u.asks = []byte("abcdefghij"), `"two"`, nil
	u.want(t, Request{}, "abcdefghij", "bytes=4-")
	if left := staged(t); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestAFileTheServerDoesNotNameIsNotContinued(t *testing.T) {
	for _, etag := range []string{"", `W/"weak"`, `"` + strings.Repeat("x", 200) + `"`} {
		u := serve(t, "0123456789")
		u.etag, u.cut = etag, 4
		if _, err := u.get(t, Request{}); err == nil {
			t.Fatal("half a file was taken for the whole")
		}
		u.asks = nil
		u.want(t, Request{}, "0123456789", "")
		if left := staged(t); len(left) != 0 {
			t.Errorf("left behind: %v", left)
		}
	}
}

func TestAFileThatWasCompleteIsOnlyStored(t *testing.T) {
	u := serve(t, "0123456789")
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	part, err := findPartial(store, u.URL+"/disk.qcow2")
	if err != nil {
		t.Fatal(err)
	}
	if err := part.restart(u.etag); err != nil {
		t.Fatal(err)
	}
	if err := part.append(strings.NewReader("0123456789")); err != nil {
		t.Fatal(err)
	}
	part.release()
	u.want(t, Request{}, "0123456789", "bytes=10-")
}

// TestAPartThatIsNoPartIsRefused: the server says that the file ends before the part does.
func TestAPartThatIsNoPartIsRefused(t *testing.T) {
	u := serve(t, "0123456789")
	u.cut = 4
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("half a file was taken for the whole")
	}
	right := u.Config.Handler
	u.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes */3")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	})
	if got, err := u.get(t, Request{}); err == nil || !strings.Contains(err.Error(), "refused to continue") {
		t.Errorf("a part of 4 bytes of a file of 3: %q, %v", got, err)
	}
	u.Config.Handler, u.asks = right, nil
	u.want(t, Request{}, "0123456789", "") // from the start: the part is gone
}

func TestAnErrorOfTheServerIsNoFile(t *testing.T) {
	u := serve(t, "one")
	u.Config.Handler = http.NotFoundHandler()
	if _, err := u.get(t, Request{}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("error %v", err)
	}
}

func TestAnAnswerFromAnotherPlaceIsRefused(t *testing.T) {
	u := serve(t, "0123456789")
	u.cut = 4
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("half a file was taken for the whole")
	}
	right := u.Config.Handler
	u.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 5-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("56789"))
	})
	if got, err := u.get(t, Request{}); err == nil {
		t.Errorf("a file with a hole was taken: %q", got)
	}
	u.Config.Handler, u.asks = right, nil
	u.want(t, Request{}, "0123456789", "")
}

func TestAShortPartIsNotTheWholeFile(t *testing.T) {
	u := serve(t, "0123456789")
	u.cut = 4
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("half a file was taken for the whole")
	}
	right := u.Config.Handler
	u.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 4-5/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("45"))
	})
	if _, err := u.get(t, Request{}); err == nil || !strings.Contains(err.Error(), "6 of 10 bytes") {
		t.Fatalf("a part that ends early: %v", err)
	}
	u.Config.Handler, u.asks = right, nil
	u.want(t, Request{}, "0123456789", "bytes=6-")
}

func TestAPartThatIsTooLongIsRefused(t *testing.T) {
	u := serve(t, "0123456789")
	u.cut = 4
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("half a file was taken for the whole")
	}
	right := u.Config.Handler
	u.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 4-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("456789ab"))
	})
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("more than the file was taken for the file")
	}
	u.Config.Handler, u.asks = right, nil
	u.want(t, Request{}, "0123456789", "")
}

func TestAPartOfAFileOfUnknownSizeIsRefused(t *testing.T) {
	u := serve(t, "0123456789")
	u.cut = 4
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("half a file was taken for the whole")
	}
	right := u.Config.Handler
	u.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 4-5/*")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("45"))
	})
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("a part of a file of unknown size was taken for the rest")
	}
	u.Config.Handler, u.asks = right, nil
	u.want(t, Request{}, "0123456789", "")
}

// TestARefreshMendsADamagedEntry: the manifest or the record of an entry is a file like the one it names.
func TestARefreshMendsADamagedEntry(t *testing.T) {
	for part, digestOf := range map[string]func(index, manifest string) string{
		"manifest": func(index, _ string) string { return index },
		"record":   func(_, manifest string) string { return manifest },
	} {
		for name, harm := range map[string]func(string) error{
			"damaged": func(path string) error {
				return errors.Join(os.Chmod(path, 0o600), os.WriteFile(path, []byte("{}"), 0o600))
			},
			"lost": os.Remove,
		} {
			t.Run(part+" "+name, func(t *testing.T) {
				u := serve(t, "content")
				u.want(t, Request{}, "content", "")
				store, err := storekit.Open()
				if err != nil {
					t.Fatal(err)
				}
				var index struct{ Manifests []struct{ Digest string } }
				readJSON(t, filepath.Join(store.Dir(), "index.json"), &index)
				var manifest struct{ Config struct{ Digest string } }
				at, err := store.BlobPath(index.Manifests[0].Digest)
				if err != nil {
					t.Fatal(err)
				}
				readJSON(t, at, &manifest)
				harmed, err := store.BlobPath(digestOf(index.Manifests[0].Digest, manifest.Config.Digest))
				if err != nil {
					t.Fatal(err)
				}
				if err := harm(harmed); err != nil {
					t.Fatal(err)
				}
				if _, err := u.get(t, Request{}); !errors.Is(err, ErrDamaged) {
					t.Errorf("without a refresh: %v", err)
				}
				u.asks = nil
				u.want(t, Request{Refresh: true}, "content", "")
				u.asks = nil
				u.want(t, Request{}, "content")
			})
		}
	}
}

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

// TestAPatternInTheCacheRootIsAName: a directory may have characters a glob gives a meaning.
func TestAPatternInTheCacheRootIsAName(t *testing.T) {
	u := serve(t, "0123456789")
	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(t.TempDir(), "a[b]c"))
	u.cut = 4
	if _, err := u.get(t, Request{}); err == nil {
		t.Fatal("half a file was taken for the whole")
	}
	u.asks = nil
	u.want(t, Request{}, "0123456789", "bytes=4-")
}

func TestALostBlobIsDownloadedAgain(t *testing.T) {
	u := serve(t, "one")
	u.want(t, Request{}, "one", "")
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.BlobPath("sha256:" + sha("one"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	u.want(t, Request{}, "one", "")
}

// TestADamagedFileIsNoAnswer: without a refresh, the user is told how to repair it, and the server is not asked.
func TestADamagedFileIsNoAnswer(t *testing.T) {
	for name, pinned := range map[string]string{"no digest": "", "a digest": sha("content")} {
		t.Run(name, func(t *testing.T) {
			u := serve(t, "content")
			u.want(t, Request{SHA256: pinned}, "content", "")
			damage(t, "content")
			if got, err := u.get(t, Request{SHA256: pinned}); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "--refresh") {
				t.Errorf("got %q, %v", got, err)
			}
			if len(u.asks) != 0 {
				t.Errorf("the server was asked %q", u.asks)
			}
		})
	}
}

// TestARefreshedFileIsNotLost: a refresh replaces the entry and a sweep takes the file before, while others ask for it.
// They get one of the two, and none asks the server.
func TestARefreshedFileIsNotLost(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	const address = "http://127.0.0.1/file"
	put := func(n int) string {
		dgst, err := store.PutBlob(fmt.Append(nil, "content ", n))
		if err := errors.Join(err, record(store, address, dgst, "")); err != nil {
			t.Fatal(err)
		}
		return dgst
	}
	before := put(0)
	end := make(chan struct{})
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			for {
				select {
				case <-end:
					return
				default:
				}
				if dgst, there, err := stored(store, Request{URL: address}); err != nil || !there {
					t.Errorf("%q, %t, %v", dgst, there, err)
					return
				}
			}
		})
	}
	for n := range 200 {
		now := put(n + 1)
		if err := store.RemoveBlob(before); err != nil {
			t.Error(err)
			break
		}
		before = now
	}
	close(end)
	readers.Wait()
}

// TestAReaderTakesNoLock: a stored file is given out, and damage is told, while a sweep has the store for itself
// (D-STORE-3).
func TestAReaderTakesNoLock(t *testing.T) {
	for name, pinned := range map[string]string{"no digest": "", "a digest": sha("content")} {
		t.Run(name, func(t *testing.T) {
			u := serve(t, "content")
			u.want(t, Request{SHA256: pinned}, "content", "")
			store, err := storekit.Open()
			if err != nil {
				t.Fatal(err)
			}
			blobs, err := os.Open(filepath.Join(store.Dir(), "blobs"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = blobs.Close() }()
			if err := syscall.Flock(int(blobs.Fd()), syscall.LOCK_EX); err != nil {
				t.Fatal(err)
			}
			began := time.Now()
			u.asks = nil
			u.want(t, Request{SHA256: pinned}, "content")
			damage(t, "content")
			if _, err := u.get(t, Request{SHA256: pinned}); !errors.Is(err, ErrDamaged) || time.Since(began) > 10*time.Second {
				t.Errorf("after %v: %v", time.Since(began), err)
			}
		})
	}
}

// TestASweepTakesNoDownload: a sweep that runs all the time takes nothing that has not its entry yet.
func TestASweepTakesNoDownload(t *testing.T) {
	u := serve(t, "content")
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	stop := sweeptest.Start(t, store.UnreferencedBlobs, func(b storekit.UnreferencedBlob) error { return store.RemoveBlob(b.Digest) }, storekit.ErrInUse, storekit.ErrBusy)
	for n := range 60 {
		// The second address has the content of the first one, which no entry holds any more.
		for _, address := range []string{"/a", "/b"} {
			if _, err := u.get(t, Request{URL: fmt.Sprintf("%s%s%d", u.URL, address, n), SHA256: sha("content")}); err != nil {
				t.Error(err)
			}
			if _, err := store.DeleteEntry(Key(fmt.Sprintf("%s%s%d", u.URL, address, n))); err != nil {
				t.Error(err)
			}
		}
	}
	if stop() == 0 {
		t.Error("the sweep took nothing, so this test shows nothing")
	}
}

// damage writes other content into the stored file of this content.
func damage(t *testing.T, content string) {
	t.Helper()
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.BlobPath("sha256:" + sha(content))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(blob, 0o600), os.WriteFile(blob, []byte("consent"), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// TestARefreshDownloadsADamagedFileAgain, also when the file on the server is the same, and when a digest pins it: the
// request names no version, so the server sends all of it.
func TestARefreshDownloadsADamagedFileAgain(t *testing.T) {
	for name, pinned := range map[string]string{"no digest": "", "a digest": sha("content")} {
		t.Run(name, func(t *testing.T) {
			u := serve(t, "content")
			u.want(t, Request{SHA256: pinned}, "content", "")
			damage(t, "content")
			u.want(t, Request{SHA256: pinned, Refresh: true}, "content", "")
		})
	}
}

func TestTheSecretIsSent(t *testing.T) {
	u := serve(t, "one")
	u.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Header.Get("Authorization")))
	})
	u.want(t, Request{Secret: "s"}, "Bearer s")
}

func TestTwoAtOnceDownloadOnce(t *testing.T) {
	u := serve(t, "one")
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if got, err := u.get(t, Request{}); err != nil || got != "one" {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
	all.Wait()
	if len(u.asks) != 1 {
		t.Errorf("the server was asked %d times", len(u.asks))
	}
}

func TestAFileOfThisHost(t *testing.T) {
	u := serve(t, "")
	path := filepath.Join(t.TempDir(), "a b")
	if err := os.WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	address := "file://" + strings.ReplaceAll(path, " ", "%20")
	u.want(t, Request{URL: address}, "one")
	if err := os.WriteFile(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	u.want(t, Request{URL: address}, "one")
	u.want(t, Request{URL: address, Refresh: true}, "two")
	if _, err := u.get(t, Request{URL: "file://" + t.TempDir()}); err == nil {
		t.Error("a directory was taken for a file")
	}
	u.want(t, Request{URL: "file://localhost" + strings.ReplaceAll(path, " ", "%20")}, "two")
	if _, err := u.get(t, Request{URL: "file://elsewhere" + path}); err == nil {
		t.Error("the file of another host was taken")
	}
}

func TestAViewIsTheStoredFile(t *testing.T) {
	u := serve(t, "one")
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	dgst, err := Get(context.Background(), store, Request{URL: u.URL})
	if err != nil {
		t.Fatal(err)
	}
	path, err := View(store, dgst, ".qcow2")
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.BlobPath(dgst)
	if err != nil {
		t.Fatal(err)
	}
	if same, err := storekit.SameFile(blob, path); err != nil || !same || filepath.Base(path) != sha("one")+".qcow2" {
		t.Errorf("the view %s: %v, %v", path, same, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o555 {
		t.Errorf("the view is %v, %v", info, err)
	}
	// A program may have the path open, so a second call does not touch it.
	long := time.Unix(1e9, 0)
	if err := os.Chtimes(filepath.Dir(path), long, long); err != nil {
		t.Fatal(err)
	}
	if again, err := View(store, dgst, ".qcow2"); err != nil || again != path {
		t.Errorf("again %s, %v", again, err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.ModTime().Equal(long) {
		t.Errorf("the view was made anew: %v, %v", info, err)
	}
}

// TestTwoRuntimeRootsDoNotMeet: a second download with another runtime root does not wait for the first one, and
// downloads the same URL beside it. The first one has half of the file when the second one starts.
func TestTwoRuntimeRootsDoNotMeet(t *testing.T) {
	for name, etag := range map[string]string{"the server names the file": `"one"`, "it does not": ""} {
		t.Run(name, func(t *testing.T) {
			u := serve(t, "0123456789")
			half, goOn := make(chan struct{}), make(chan struct{})
			asked := 0
			u.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				u.mu.Lock()
				asked++
				first := asked == 1
				u.mu.Unlock()
				if etag != "" {
					w.Header().Set("ETag", etag)
				}
				w.Header().Set("Content-Length", "10")
				if !first {
					if r.Header.Get("Range") != "" {
						t.Error("the second one continues the file of the first one")
					}
					_, _ = w.Write([]byte("0123456789"))
					return
				}
				_, _ = w.Write([]byte("01234"))
				w.(http.Flusher).Flush()
				close(half)
				<-goOn
				_, _ = w.Write([]byte("56789"))
			})
			store, err := storekit.Open()
			if err != nil {
				t.Fatal(err)
			}
			get := func() error {
				dgst, err := Get(context.Background(), store, Request{URL: u.URL + "/disk.qcow2"})
				if err != nil {
					return err
				}
				if data, err := store.ReadBlob(dgst); err != nil || string(data) != "0123456789" {
					return fmt.Errorf("got %q, %w", data, err)
				}
				return nil
			}
			first := make(chan error, 1)
			go func() { first <- get() }()
			<-half
			t.Setenv("CHARLY_RUNTIME_DIR", t.TempDir())
			second := get()
			close(goOn)
			if err := errors.Join(second, <-first, get()); err != nil {
				t.Error(err)
			}
			if left := staged(t); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

// TestManyAskForOneView: each of them finds the whole file, at every moment.
func TestManyAskForOneView(t *testing.T) {
	u := serve(t, "content")
	if _, err := u.get(t, Request{}); err != nil {
		t.Fatal(err)
	}
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		dir, err := storekit.CacheSubdir("download")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		var all sync.WaitGroup
		for range 8 {
			all.Go(func() {
				path, err := View(store, "sha256:"+sha("content"), ".txt")
				if err != nil {
					t.Error(err)
					return
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != "content" {
					t.Errorf("the view has %q, %v", got, err)
				}
			})
		}
		all.Wait()
		if is, err := os.Stat(dir); err != nil || is.Mode().Perm() != 0o700 {
			t.Fatalf("the directory of the views: %v, %v, want one that only the user can open", is, err)
		}
	}
}
