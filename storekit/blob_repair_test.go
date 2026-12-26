package storekit

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestStoringContentAgainMendsItsFile (D-STORE-3): content that was stored without an error can be read, also when the
// file the store had of it was damaged before. A file that is right stays the same file.
func TestStoringContentAgainMendsItsFile(t *testing.T) {
	ways := map[string]func(s *Store, beside string) (string, error){
		"PutBlob": func(s *Store, _ string) (string, error) { return s.PutBlob([]byte("content")) },
		"an archive": func(s *Store, beside string) (string, error) {
			parts := newImageParts(t, "content")
			archive := writeImageArchive(t, beside+".tar", "example.org/a:b", parts, true)
			if _, err := s.Images().Add(archive, "example.org/a:b"); err != nil {
				return "", err
			}
			return DigestOf(parts.layer)
		},
		"PutTree": func(s *Store, _ string) (string, error) {
			from := t.TempDir()
			if err := os.WriteFile(filepath.Join(from, "f"), []byte("content"), 0o600); err != nil {
				return "", err
			}
			tree, err := s.PutTree(from, testTree)
			if err != nil {
				return "", err
			}
			e, err := s.ReadTree(tree)
			if err != nil {
				return "", err
			}
			return e.Files["f"].Digest, nil
		},
		"AddFile": func(s *Store, beside string) (string, error) {
			if err := os.WriteFile(beside, []byte("content"), 0o600); err != nil {
				return "", err
			}
			return s.AddFile(beside, "")
		},
	}
	for way, store := range ways {
		for name, wrong := range map[string]string{"emptied": "", "changed": "consent", "longer": "content, and more"} {
			t.Run(way+" "+name, func(t *testing.T) {
				dir := t.TempDir()
				s, beside := OpenStoreDir(filepath.Join(dir, "store")), filepath.Join(dir, "beside")
				dgst, err := store(s, beside)
				if err != nil {
					t.Fatal(err)
				}
				blob, _ := s.BlobPath(dgst)
				right, err := os.Stat(blob)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store(s, beside); err != nil {
					t.Fatal(err)
				}
				if again, err := os.Stat(blob); err != nil || !os.SameFile(right, again) {
					t.Errorf("a file that was right is another one now: %v", err)
				}
				damage(t, blob, []byte(wrong))
				if _, err := s.ReadBlob(dgst); err == nil {
					t.Fatal("the damage does not show")
				}
				if _, err := store(s, beside); err != nil {
					t.Fatal(err)
				}
				view := filepath.Join(dir, "view")
				if err := s.LinkBlob(dgst, view); err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(view); err != nil || string(got) != "content" {
					t.Errorf("a view has %q, %v", got, err)
				}
				if is, err := os.Stat(blob); err != nil || is.Mode().Perm() != blobMode {
					t.Errorf("the mended file: %v, %v", is.Mode(), err)
				}
				if left, err := filepath.Glob(filepath.Join(filepath.Dir(blob), "*"+tempSuffix)); err != nil || len(left) != 0 {
					t.Errorf("left in the store: %v, %v", left, err)
				}
				if _, err := os.Stat(beside); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("beside the store: %v", err)
				}
			})
		}
	}
}

// TestManyMendOneFile: each of them can read the content as soon as its own put has returned.
func TestManyMendOneFile(t *testing.T) {
	s := OpenStoreDir(t.TempDir())
	for range 20 {
		dgst, err := s.PutBlob([]byte("content"))
		if err != nil {
			t.Fatal(err)
		}
		blob, _ := s.BlobPath(dgst)
		damage(t, blob, []byte("consent"))
		var all sync.WaitGroup
		for range 8 {
			all.Go(func() {
				if _, err := s.PutBlob([]byte("content")); err != nil {
					t.Error(err)
				} else if _, err := s.ReadBlob(dgst); err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
	}
}

// TestNoBlobIsMendedThroughALink: what stands at the path of a blob and is no file is refused, and stays.
func TestNoBlobIsMendedThroughALink(t *testing.T) {
	dir := t.TempDir()
	s, dgst := OpenStoreDir(filepath.Join(dir, "store")), "sha256:ed7002b439e9ac845f22357d822bac1444730fbdb6016d3ec9432297b9ec9f73"
	blob, err := s.BlobPath(dgst)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	if err := errors.Join(os.MkdirAll(filepath.Dir(blob), 0o755), os.WriteFile(other, []byte("other"), 0o600), os.Symlink(other, blob)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutBlob([]byte("content")); err == nil {
		t.Error("a link was taken for the file of a blob")
	}
	if got, err := os.ReadFile(other); err != nil || string(got) != "other" {
		t.Errorf("the file behind the link has %q, %v", got, err)
	}
}

// TestATreeIsIntactWithEachOfItsFiles: neither its list nor a file of it may be damaged or lost.
func TestATreeIsIntactWithEachOfItsFiles(t *testing.T) {
	from := t.TempDir()
	if err := errors.Join(os.WriteFile(filepath.Join(from, "f"), []byte("content"), 0o600), os.WriteFile(filepath.Join(from, "g"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	s := OpenStoreDir(t.TempDir())
	put := func() (string, []string) {
		tree, err := s.PutTree(from, testTree)
		if err != nil {
			t.Fatal(err)
		}
		blobs, err := s.Blobs()
		if err != nil || len(blobs) != 3 {
			t.Fatalf("the store has %v, %v", blobs, err)
		}
		return tree, blobs
	}
	tree, blobs := put()
	for _, dgst := range blobs {
		path, _ := s.BlobPath(dgst)
		for what, spoil := range map[string]func(){
			"damaged": func() { damage(t, path, []byte("other")) },
			"lost":    func() { _ = os.Remove(path) },
		} {
			if ok, err := s.IntactTree(tree); err != nil || !ok {
				t.Fatalf("a tree that is right: %v, %v", ok, err)
			}
			spoil()
			if ok, err := s.IntactTree(tree); err != nil || ok {
				t.Errorf("with %s %s: %v, %v", dgst, what, ok, err)
			}
			put()
		}
	}
}
