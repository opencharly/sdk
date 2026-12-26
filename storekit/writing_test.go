package storekit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/opencharly/sdk/internal/sweeptest"
)

// TestASweepTakesNothingThatIsBeingStored: writers and a sweep run at the same time, and each entry gets its content.
func TestASweepTakesNothingThatIsBeingStored(t *testing.T) {
	s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
	images := s.Images()
	stop := sweeptest.Start(t, s.UnreferencedBlobs, func(b UnreferencedBlob) error { return s.RemoveBlob(b.Digest) }, ErrInUse)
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
