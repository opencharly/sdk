package storekit

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// layoutOf writes an image layout with one layer into a new directory and returns the directory and the digest of the
// layer.
func layoutOf(t *testing.T, layer string) (dir, layerDigest string) {
	t.Helper()
	dir = t.TempDir()
	s := OpenStoreDir(dir)
	put := func(mediaType, content string) indexDescriptor {
		dgst, err := s.PutBlob([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		return indexDescriptor{MediaType: mediaType, Digest: dgst, Size: int64(len(content))}
	}
	content := put("application/vnd.oci.image.layer.v1.tar", layer)
	manifest, err := json.Marshal(entryManifest{
		SchemaVersion: 2, MediaType: mediaTypeOCIManifest,
		Config: put("application/vnd.oci.image.config.v1+json", `{}`), Layers: []indexDescriptor{content},
	})
	if err != nil {
		t.Fatal(err)
	}
	image := put(mediaTypeOCIManifest, string(manifest))
	image.Annotations = map[string]string{AnnotationRefName: "a name", AnnotationCreated: "2026-01-01T00:00:00Z"}
	writeIndex(t, dir, image)
	if err := s.EnsureLayout(); err != nil {
		t.Fatal(err)
	}
	return dir, content.Digest
}

func writeIndex(t *testing.T, dir string, images ...indexDescriptor) {
	t.Helper()
	raw, err := json.Marshal(storeIndex{SchemaVersion: 2, Manifests: images})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, indexFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func imageIn(t *testing.T, dir string) indexDescriptor {
	t.Helper()
	var idx storeIndex
	if err := readJSONFile(filepath.Join(dir, indexFile), &idx); err != nil {
		t.Fatal(err)
	}
	return idx.Manifests[0]
}

// TestAnArtifactGoesInAndOut (D-PROTO-22): the view of an artifact is an image layout with what the directory had,
// without the directory. The first artifact of a key stays.
func TestAnArtifactGoesInAndOut(t *testing.T) {
	above := t.TempDir()
	s, view := OpenStoreDir(filepath.Join(above, "cache", "store")), filepath.Join(above, "views", "artifact")
	t.Cleanup(func() { _ = RemoveView(view) })
	dir, _ := layoutOf(t, "first")
	want := contents(t, dir)
	if err := s.PutArtifact("artifact/a", dir); err != nil {
		t.Fatal(err)
	}
	other, _ := layoutOf(t, "second")
	if err := errors.Join(os.RemoveAll(dir), s.PutArtifact("artifact/a", other)); err != nil {
		t.Fatal(err)
	}
	e, err := s.ReadEntry("artifact/a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ViewTree(e.Tree, view); err != nil {
		t.Fatal(err)
	}
	got := contents(t, view)
	if index := got[indexFile]; strings.Contains(index, "a name") || strings.Contains(index, "2026-01-01") {
		t.Errorf("the index says who made it, or when: %s", index)
	}
	delete(got, indexFile)
	delete(want, indexFile)
	if !maps.Equal(got, want) {
		t.Errorf("the view has %v, want %v", got, want)
	}
	if imageIn(t, view).Digest == imageIn(t, other).Digest {
		t.Error("the second artifact has the key")
	}
	for _, private := range []string{s.Dir(), filepath.Dir(view)} {
		if is, err := os.Stat(private); err != nil || is.Mode().Perm() != privateDirMode {
			t.Errorf("%s: %v, %v", private, is.Mode(), err)
		}
	}
}

// TestADirectoryThatHoldsNoWholeArtifactLeavesNothing (D-PROTO-22), also when the store has the blob that is missing
// or wrong in the directory.
func TestADirectoryThatHoldsNoWholeArtifactLeavesNothing(t *testing.T) {
	blob := func(t *testing.T, dir, dgst string) string {
		path, err := OpenStoreDir(dir).BlobPath(dgst)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, spoil := range map[string]func(t *testing.T, dir, layer string) error{
		"no index":  func(_ *testing.T, dir, _ string) error { return os.Remove(filepath.Join(dir, indexFile)) },
		"no marker": func(_ *testing.T, dir, _ string) error { return os.Remove(filepath.Join(dir, LayoutFile)) },
		"another version": func(_ *testing.T, dir, _ string) error {
			return os.WriteFile(filepath.Join(dir, LayoutFile), []byte(`{"imageLayoutVersion":"2.0.0"}`), 0o600)
		},
		"an old index": func(_ *testing.T, dir, _ string) error {
			raw, err := os.ReadFile(filepath.Join(dir, indexFile))
			old := bytes.Replace(raw, []byte(`"schemaVersion":2`), []byte(`"schemaVersion":1`), 1)
			if bytes.Equal(raw, old) {
				return errors.New("the index has no version")
			}
			return errors.Join(err, os.WriteFile(filepath.Join(dir, indexFile), old, 0o600))
		},
		"a directory for a layer": func(t *testing.T, dir, layer string) error {
			at := blob(t, dir, layer)
			return errors.Join(os.Remove(at), os.Mkdir(at, 0o700))
		},
		"no artifact":   func(t *testing.T, dir, _ string) error { writeIndex(t, dir); return nil },
		"two artifacts": func(t *testing.T, dir, _ string) error { is := imageIn(t, dir); writeIndex(t, dir, is, is); return nil },
		"several platforms": func(t *testing.T, dir, _ string) error {
			raw, err := os.ReadFile(filepath.Join(dir, indexFile))
			if err != nil {
				return err
			}
			dgst, err := OpenStoreDir(dir).PutBlob(raw)
			writeIndex(t, dir, indexDescriptor{MediaType: MediaTypeOCIIndex, Digest: dgst, Size: int64(len(raw))})
			return err
		},
		"a missing layer": func(t *testing.T, dir, layer string) error { return os.Remove(blob(t, dir, layer)) },
		"a wrong layer": func(t *testing.T, dir, layer string) error {
			damage(t, blob(t, dir, layer), []byte("other"))
			return nil
		},
		"a wrong manifest": func(t *testing.T, dir, _ string) error {
			damage(t, blob(t, dir, imageIn(t, dir).Digest), []byte("{}"))
			return nil
		},
		"a linked index": func(t *testing.T, dir, _ string) error {
			at, beside := filepath.Join(dir, indexFile), filepath.Join(t.TempDir(), "index")
			return errors.Join(os.Rename(at, beside), os.Symlink(beside, at))
		},
		"a linked directory": func(t *testing.T, dir, _ string) error {
			at, beside := filepath.Join(dir, blobDir), filepath.Join(t.TempDir(), "blobs")
			return errors.Join(os.Rename(at, beside), os.Symlink(beside, at))
		},
		"a linked layer": func(t *testing.T, dir, layer string) error {
			at, beside := blob(t, dir, layer), filepath.Join(t.TempDir(), "layer")
			return errors.Join(os.Rename(at, beside), os.Symlink(beside, at))
		},
	} {
		for _, before := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
				if before {
					whole, _ := layoutOf(t, "layer")
					if err := s.PutArtifact("artifact/before", whole); err != nil {
						t.Fatal(err)
					}
				}
				had, err := s.Blobs()
				if err != nil {
					t.Fatal(err)
				}
				dir, layer := layoutOf(t, "layer")
				if err := spoil(t, dir, layer); err != nil {
					t.Fatal(err)
				}
				if err := s.PutArtifact("artifact/a", dir); !errors.Is(err, ErrInvalidArtifact) {
					t.Errorf("the answer is %v", err)
				}
				if _, there, err := s.LookupEntry("artifact/a"); err != nil || there {
					t.Errorf("an entry: %v, %v", there, err)
				}
				if has, err := s.Blobs(); err != nil || len(has) != len(had) {
					t.Errorf("the store has %d blobs, had %d, %v", len(has), len(had), err)
				}
				if left, err := filepath.Glob(filepath.Join(s.Dir(), blobDir, "*", "*"+tempSuffix)); err != nil || len(left) != 0 {
					t.Errorf("left behind: %v, %v", left, err)
				}
			})
		}
	}
}

// TestAStoreThatFailsBlamesNoDirectory: only the maker of the directory gets ErrInvalidArtifact.
func TestAStoreThatFailsBlamesNoDirectory(t *testing.T) {
	dir, _ := layoutOf(t, "layer")
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := OpenStoreDir(file).PutArtifact("artifact/a", dir); err == nil || errors.Is(err, ErrInvalidArtifact) {
		t.Errorf("the answer is %v", err)
	}
}

// TestManyPutAndViewOneArtifact: each of them reads the whole artifact after its own put.
func TestManyPutAndViewOneArtifact(t *testing.T) {
	above := t.TempDir()
	s, view := OpenStoreDir(filepath.Join(above, "store")), filepath.Join(above, "views", "artifact")
	t.Cleanup(func() { _ = RemoveView(view) })
	dir, layer := layoutOf(t, "layer")
	var all sync.WaitGroup
	for range 16 {
		all.Go(func() {
			if err := s.PutArtifact("artifact/a", dir); err != nil {
				t.Error(err)
				return
			}
			e, err := s.ReadEntry("artifact/a")
			if err != nil {
				t.Error(err)
				return
			}
			if err := s.ViewTree(e.Tree, view); err != nil {
				t.Error(err)
			} else if got, err := OpenStoreDir(view).ReadBlob(layer); err != nil || string(got) != "layer" {
				t.Errorf("the layer is %q, %v", got, err)
			}
		})
	}
	all.Wait()
	if loose, err := s.UnreferencedBlobs(); err != nil || len(loose) != 0 {
		t.Errorf("no entry has %v, %v", loose, err)
	}
}
