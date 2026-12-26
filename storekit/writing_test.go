package storekit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/opencharly/sdk/internal/sweeptest"
)

// TestASweepTakesNothingThatIsBeingStored: writers and a sweep run at the same time, and each entry gets its content.
func TestASweepTakesNothingThatIsBeingStored(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	images := s.Images()
	stop := sweeptest.Start(t, s.UnreferencedBlobs, func(b UnreferencedBlob) error { return s.RemoveBlob(b.Digest) }, ErrInUse, ErrBusy)
	var writers sync.WaitGroup
	for w := range 4 {
		writers.Go(func() {
			for n := range 15 {
				name, content := fmt.Sprintf("example.invalid/writer%d:latest", w), fmt.Sprintf("content %d of %d", n, w)
				if err := storeEntry(s, fmt.Sprintf("test/%d", w), content); err != nil {
					t.Error(err)
				}
				layout, _ := layoutOf(t, content)
				if err := s.PutArtifact("artifact/"+content, layout); err != nil {
					t.Error(err)
				}
				archive := writeImageArchive(t, filepath.Join(t.TempDir(), "image.tar"), name, newImageParts(t, content), true)
				if _, err := images.Add(archive, name); err != nil {
					t.Error(err)
				}
			}
		})
	}
	writers.Wait()
	if stop() == 0 {
		t.Error("the sweep took nothing, so this test shows nothing")
	}
}

func storeEntry(s *Store, key, content string) (err error) {
	release, err := s.Writing()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	dgst, err := s.PutBlob([]byte(content))
	if err != nil {
		return err
	}
	_, err = s.PutEntry(Entry{Key: key, MediaType: "application/vnd.opencharly.test.v1", Payload: dgst})
	return err
}

// TestABlobIsAFile: a directory or a link in the place of a blob is none, also when the link leads to the content.
func TestABlobIsAFile(t *testing.T) {
	for name, make := range map[string]func(at, beside string) error{
		"a directory": func(at, _ string) error { return os.Mkdir(at, 0o700) },
		"a link":      func(at, beside string) error { return os.Symlink(beside, at) },
	} {
		t.Run(name, func(t *testing.T) {
			s, beside := OpenStoreDir(filepath.Join(t.TempDir(), "store")), filepath.Join(t.TempDir(), "beside")
			dgst, err := s.PutBlob([]byte("content"))
			if err != nil {
				t.Fatal(err)
			}
			at, err := s.BlobPath(dgst)
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(os.Rename(at, beside), make(at, beside)); err != nil {
				t.Fatal(err)
			}
			if s.HasBlob(dgst) {
				t.Error("the store says that it has the blob")
			}
			if list, err := s.Blobs(); err != nil || len(list) != 0 {
				t.Errorf("the store lists %v, %v", list, err)
			}
			if free, err := s.UnreferencedBlobs(); err != nil || len(free) != 0 {
				t.Errorf("a sweep would take %v, %v", free, err)
			}
			if same, err := SameFile(at, beside); same || err != nil {
				t.Errorf("a view of it is right: %v, %v", same, err)
			}
			if ok, err := s.Intact(dgst); ok || err == nil {
				t.Errorf("intact: %v, %v", ok, err)
			}
			if _, err := s.ReadBlob(dgst); err == nil {
				t.Error("it is read")
			}
			if _, err := s.PutEntry(Entry{Key: "test/a", MediaType: "application/vnd.opencharly.test.v1", Payload: dgst}); err == nil {
				t.Error("an entry has it")
			}
			if _, err := s.PutBlob([]byte("content")); err == nil {
				t.Error("storing the content again reports success")
			}
		})
	}
}

// nothingUnfinished checks that nothing is left in the staging directory beside the store.
func nothingUnfinished(t *testing.T, s *Store) {
	t.Helper()
	staging, err := s.staging()
	if err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(staging); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
}

// TestNothingUnfinishedStandsInTheStore: a process that is killed while it stores something leaves nothing in the store
// that is not whole.
func TestNothingUnfinishedStandsInTheStore(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	if err := storeEntry(s, "test/a", "content"); err != nil {
		t.Fatal(err)
	}
	was := contents(t, s.Dir())
	content := []byte("the next content")
	dgst, err := DigestOf(content)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := s.stage(bytes.NewReader(content), dgst, false)
	if err != nil {
		t.Fatal(err)
	}
	if is := contents(t, s.Dir()); !maps.Equal(was, is) {
		t.Errorf("the store has %v, had %v", is, was)
	}
	blob.discard()
	nothingUnfinished(t, s)
}

// TestALinkIsNoFileToAdd: neither the link nor the file it leads to becomes a blob.
func TestALinkIsNoFileToAdd(t *testing.T) {
	s, dir := OpenStoreDir(filepath.Join(t.TempDir(), "store")), t.TempDir()
	file, link := filepath.Join(dir, "file"), filepath.Join(dir, "link")
	if err := errors.Join(os.WriteFile(file, []byte("content"), 0o600), os.Symlink(file, link)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, dir} {
		if dgst, err := s.AddFile(path, ""); err == nil {
			t.Errorf("%s is the blob %s", path, dgst)
		}
	}
	if is, err := os.Stat(file); err != nil || is.Mode().Perm() != 0o600 {
		t.Errorf("the file the link leads to: %v, %v", is.Mode(), err)
	}
	if _, err := s.PutBlob([]byte("content")); err != nil {
		t.Errorf("the content cannot be stored any more: %v", err)
	}
}

// TestALongWriterMakesTheStoreBusy: who waits for too long learns that another process has the store, and one that is
// told to end learns that.
func TestALongWriterMakesTheStoreBusy(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	written, err := s.Writing()
	if err != nil {
		t.Fatal(err)
	}
	blobs := filepath.Join(s.Dir(), blobDir)
	if _, err := lockDirWithin(t.Context(), blobs, syscall.LOCK_EX, 20*time.Millisecond); !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), blobs) {
		t.Errorf("a sweep: %v, want ErrBusy and the directory", err)
	}
	ended, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer end()
	if _, err := lockDirWithin(ended, blobs, syscall.LOCK_EX, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a sweep that has to end: %v, want its own deadline", err)
	}
	if err := written(); err != nil {
		t.Fatal(err)
	}
	release, err := s.sweeping()
	if err != nil {
		t.Fatalf("after the writer: %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
}

// slowly is a context that stops whoever looks at it more than `after` times, until the test goes on.
type slowly struct {
	context.Context
	once         sync.Once
	stopped, on  chan struct{}
	after, looks atomic.Int32
}

func (c *slowly) Err() error {
	if c.looks.Add(1) > c.after.Load() {
		c.once.Do(func() { close(c.stopped); <-c.on })
	}
	return c.Context.Err()
}

// TestTheIndexIsFreeWhileAnImageIsChecked: an image can have many gigabytes, and every writer needs the lock of the index.
func TestTheIndexIsFreeWhileAnImageIsChecked(t *testing.T) {
	root := t.TempDir()
	s := OpenStoreDir(filepath.Join(root, "store"))
	layout, _ := layoutOf(t, "content")
	if err := s.PutArtifact("artifact/a", layout); err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(layout, indexFile))
	if err != nil {
		t.Fatal(err)
	}
	dgst, err := s.PutBlob(index)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &slowly{Context: t.Context(), stopped: make(chan struct{}), on: make(chan struct{})}
	ctx.after.Store(3) // by then it reads the image: only two looks can come before that
	done := make(chan error, 1)
	go func() {
		_, err := s.Images().PublishIndex(ctx, dgst, "example.invalid/a:latest")
		done <- err
	}()
	<-ctx.stopped
	release, err := lockDirWithin(t.Context(), s.Dir(), syscall.LOCK_EX, 20*time.Millisecond)
	if err != nil {
		t.Errorf("the index while an image is checked: %v", err)
	} else if err := release(); err != nil {
		t.Error(err)
	}
	close(ctx.on)
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// smallTree stores a directory with one file.
func smallTree(t *testing.T, s *Store) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	tree, err := s.PutTree(dir, testTree)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// TestAViewIsMadeWithoutTheLockOfTheIndex: linking a large tree takes long, and nobody has to wait for it to write an
// entry.
func TestAViewIsMadeWithoutTheLockOfTheIndex(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	tree, view := smallTree(t, s), filepath.Join(t.TempDir(), "view")
	t.Cleanup(func() { _ = RemoveView(view) })
	release, err := s.lockLayout(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	made := make(chan error, 1)
	go func() { made <- s.ViewTree(tree, view) }()
	select {
	case err := <-made:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the view waits for the lock of the index")
	}
	if err := release(); err != nil {
		t.Error(err)
	}
}

// TestAReplacedEntryIsNoDamage: an entry is replaced and a sweep takes its old manifest and its old file, while readers
// still have the index from before. No reader waits, and none finds damage.
func TestAReplacedEntryIsNoDamage(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	key := referenceKey("k")
	put := func(n int) (blobs [2]string) {
		payload, err := s.PutBlob(fmt.Append(nil, "content ", n))
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := s.PutEntry(Entry{Key: key, MediaType: mediaTypeReference, Payload: payload,
			Annotations: map[string]string{AnnotationImageName: "k", AnnotationCreated: "2026-01-02T03:04:05Z"}})
		if err != nil {
			t.Fatal(err)
		}
		return [2]string{payload, manifest}
	}
	before := put(0)
	end := make(chan struct{})
	var readers sync.WaitGroup
	for name, read := range map[string]func() error{
		"LookupEntry":       func() error { _, _, err := s.LookupEntry(key); return err },
		"Entries":           func() error { _, err := s.Entries(); return err },
		"References":        func() error { _, err := s.Images().References(); return err },
		"Lookup":            func() error { _, _, err := s.Images().Lookup("k"); return err },
		"UnreferencedBlobs": func() error { _, err := s.UnreferencedBlobs(); return err },
	} {
		for range 2 {
			readers.Go(func() {
				for {
					select {
					case <-end:
						return
					default:
					}
					if err := read(); err != nil {
						t.Errorf("%s: %v", name, err)
						return
					}
				}
			})
		}
	}
	for n := range 200 {
		now := put(n + 1)
		if err := errors.Join(s.RemoveBlob(before[0]), s.RemoveBlob(before[1])); err != nil {
			t.Error(err)
			break
		}
		before = now
	}
	close(end)
	readers.Wait()
}

// TestDamageIsToldWithoutALock: a reader does not wait for a sweep, also when it finds damage (D-STORE-3).
func TestDamageIsToldWithoutALock(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	if err := storeEntry(s, "k", "content"); err != nil {
		t.Fatal(err)
	}
	idx, err := s.readIndex()
	if err != nil {
		t.Fatal(err)
	}
	path, err := s.blobPath(idx.Manifests[0].Digest)
	if err != nil {
		t.Fatal(err)
	}
	swept, err := s.sweeping()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = swept() }()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if _, _, err := s.LookupEntry("k"); !errors.Is(err, ErrDamaged) || time.Since(began) > layoutLockWait/2 {
		t.Errorf("after %v: %v", time.Since(began), err)
	}
	began = time.Now()
	if err := OpenStoreDir(t.TempDir()).Settled(func() error { return ErrDamaged }); !errors.Is(err, ErrDamaged) || time.Since(began) > layoutLockWait/2 {
		t.Errorf("a store without an index, after %v: %v", time.Since(began), err)
	}
}

// TestDamageIsToldBesideASteadyWriter: the index is another one after each read, and the damage is real.
func TestDamageIsToldBesideASteadyWriter(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	reads := 0
	err := s.settledWithin(func() error {
		reads++
		return errors.Join(ErrDamaged, storeEntry(s, "k", fmt.Sprint(reads)))
	}, time.Second)
	if !errors.Is(err, ErrDamaged) || reads < 2 {
		t.Errorf("after %d reads: %v", reads, err)
	}
}

// TestAStoreThatWasDeletedMeanwhileHasNoDamage: a read that began before finds nothing, as a new one does.
func TestAStoreThatWasDeletedMeanwhileHasNoDamage(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	if err := storeEntry(s, "k", "content"); err != nil {
		t.Fatal(err)
	}
	reads := 0
	if err := s.Settled(func() error {
		if reads++; reads == 1 {
			return errors.Join(ErrDamaged, os.RemoveAll(s.Dir()))
		}
		_, _, err := s.LookupEntry("k")
		return err
	}); err != nil || reads != 2 {
		t.Errorf("after %d reads: %v", reads, err)
	}
}

// TestAViewNobodyFinishedGoes: a process that was killed while it made a view left a part of it.
func TestAViewNobodyFinishedGoes(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	above, tree := filepath.Join(t.TempDir(), "a[b]c"), smallTree(t, s)
	if err := s.MaterializeTree(tree, filepath.Join(above, unfinishedView+"1")); err != nil {
		t.Fatal(err)
	}
	view := filepath.Join(above, "view")
	t.Cleanup(func() { _ = RemoveView(view) })
	if err := s.ViewTree(tree, view); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(above); err != nil || len(left) != 1 || left[0].Name() != "view" {
		t.Errorf("beside the view: %v, %v", left, err)
	}
}
