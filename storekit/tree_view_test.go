package storekit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
)

const testTree = "application/vnd.opencharly.test.v1"

// damage writes over a stored file. That takes a deliberate change of its mode, because each one is read-only.
func damage(t *testing.T, blob string, data []byte) {
	t.Helper()
	if info, err := os.Stat(blob); err != nil {
		t.Fatal(err)
	} else if info.Mode()&0o222 != 0 {
		t.Errorf("the stored file %s can be written: %v", blob, info.Mode())
	}
	if err := errors.Join(os.Chmod(blob, 0o600), os.WriteFile(blob, data, 0o600)); err != nil {
		t.Fatal(err)
	}
}

// contents says what stands below dir: a directory, the target of a link, or a file.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(dir, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, at)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			found[rel] = "directory"
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(at)
			found[rel] = "link to " + target
			return err
		}
		data, err := os.ReadFile(at)
		found[rel] = fmt.Sprintf("file %q", data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// repository is a directory with files, directories and links, as a repository can hold them.
func repository(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	at := func(rel string) string { return filepath.Join(dir, rel) }
	if err := errors.Join(
		os.MkdirAll(at("sub/empty"), 0o755),
		os.WriteFile(at("sub/plain"), []byte("same\n"), 0o644),
		os.WriteFile(at("script"), []byte("same\n"), 0o755),
		os.WriteFile(at("only.sh"), []byte("#!/bin/sh\n"), 0o755),
		os.Symlink("sub/plain", at("link")),
		os.Symlink("../script", at("sub/up")),
		os.Symlink("sub", at("directory")),
		os.Symlink("/nowhere", at("dangling")),
	); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAViewOfATreeIsWhatWasStored(t *testing.T) {
	dir, store, view := repository(t), OpenStoreDir(t.TempDir()), filepath.Join(t.TempDir(), "view")
	tree, err := store.PutTree(dir, testTree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = RemoveView(view) })
	if err := store.MaterializeTree(tree, view); err != nil {
		t.Fatal(err)
	}
	if was, is := contents(t, dir), contents(t, view); !maps.Equal(was, is) {
		t.Errorf("stored %v\nviewed %v", was, is)
	}
}

func TestAViewIsNotMadeOverWhatStandsThere(t *testing.T) {
	store, view, outside := OpenStoreDir(t.TempDir()), t.TempDir(), t.TempDir()
	tree, err := store.PutTree(repository(t), testTree)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(view, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := store.MaterializeTree(tree, view); err == nil {
		t.Error("the view was made")
	}
	if led := contents(t, outside); len(led) != 1 {
		t.Errorf("a link that stood there led out %v", led)
	}
}

// `script` and `sub/plain` have one content and two modes: the entry has both modes, and the store one file.
func TestEveryFileOfAViewIsTheStoredOne(t *testing.T) {
	dir, store, view := repository(t), OpenStoreDir(t.TempDir()), filepath.Join(t.TempDir(), "view")
	tree, err := store.PutTree(dir, testTree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = RemoveView(view) })
	if err := store.MaterializeTree(tree, view); err != nil {
		t.Fatal(err)
	}
	entry, err := store.ReadTree(tree)
	if err != nil {
		t.Fatal(err)
	}
	if script, plain := entry.Files["script"], entry.Files["sub/plain"]; script.Mode != 0o755 || plain.Mode != 0o644 || script.Digest != plain.Digest {
		t.Errorf("the entry has %+v and %+v", script, plain)
	}
	for rel, file := range entry.Files {
		at := filepath.Join(view, rel)
		blob, err := store.BlobPath(file.Digest)
		if err != nil {
			t.Fatal(err)
		}
		if same, err := SameFile(at, blob); err != nil || !same {
			t.Errorf("%s is not the stored file: %v", rel, err)
		}
		if info, err := os.Stat(at); err != nil || info.Mode() != blobMode {
			t.Errorf("%s has mode %v, %v; want %v", rel, info.Mode(), err, blobMode)
		}
	}
}

func TestATreeRefusesWhatItCannotHold(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStoreDir(t.TempDir()).PutTree(dir, testTree); err == nil {
		t.Error("a pipe was stored")
	}
}

func TestATreeCannotLeadOutOfItsView(t *testing.T) {
	store := OpenStoreDir(t.TempDir())
	content, err := store.PutBlob([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	file := TreeFile{Digest: content, Mode: 0o644}
	for name, entry := range map[string]TreeEntry{
		"a file":               {Files: map[string]TreeFile{"../out": file}},
		"an absolute file":     {Files: map[string]TreeFile{"/out": file}},
		"a link":               {Links: map[string]string{"../out": "x"}},
		"a directory":          {Dirs: []string{"../out"}},
		"a file below a link":  {Files: map[string]TreeFile{"l/out": file}, Links: map[string]string{"l": ".."}},
		"a deeper one":         {Files: map[string]TreeFile{"l/a/out": file}, Links: map[string]string{"l": ".."}},
		"a directory below it": {Dirs: []string{"l/out"}, Links: map[string]string{"l": ".."}},
		"a link below it":      {Links: map[string]string{"l": "..", "l/out": "x"}},
		"a link with a detour": {Links: map[string]string{"a/../l": "..", "l/out": "x"}},
	} {
		entry.MediaType = testTree
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := store.PutBlob(raw)
		if err != nil {
			t.Fatal(err)
		}
		above := t.TempDir()
		if err := store.MaterializeTree(tree, filepath.Join(above, "view")); err == nil {
			t.Errorf("%s: the view was made", name)
		}
		if left := contents(t, above); len(left) != 1 {
			t.Errorf("%s: %v was written", name, left)
		}
	}
}

// TestAViewOfAnEmptyDirectoryIsAnEmptyDirectory: the directory itself is stored when nothing is in it.
func TestAViewOfAnEmptyDirectoryIsAnEmptyDirectory(t *testing.T) {
	s := newTestStore(t)
	entry, err := s.PutTree(t.TempDir(), testTree)
	if err != nil {
		t.Fatal(err)
	}
	view := filepath.Join(t.TempDir(), "view")
	t.Cleanup(func() { _ = RemoveView(view) })
	if err := s.MaterializeTree(entry, view); err != nil {
		t.Fatal(err)
	}
	if below, err := os.ReadDir(view); err != nil || len(below) != 0 {
		t.Errorf("the view = %v, %v; want an empty directory", below, err)
	}
}

// TestAViewHasWhatWasStoredAndNothingElse (D-STORE-3): without a change of modes, nobody replaces a file of a view, adds one or
// takes one away, so the same tree shows the same content. Whatever else stands at its path is no view.
func TestAViewHasWhatWasStoredAndNothingElse(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("no mode stops root")
	}
	from := t.TempDir()
	if err := errors.Join(os.MkdirAll(filepath.Join(from, "sub"), 0o755), os.WriteFile(filepath.Join(from, "sub", "f"), []byte("right"), 0o600)); err != nil {
		t.Fatal(err)
	}
	s := OpenStoreDir(t.TempDir())
	tree, err := s.PutTree(from, testTree)
	if err != nil {
		t.Fatal(err)
	}
	view := filepath.Join(t.TempDir(), "above", "view")
	t.Cleanup(func() { _ = RemoveView(view) })
	if err := s.ViewTree(tree, view); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("wrong"), 0o600); err != nil {
		t.Fatal(err)
	}
	for what, change := range map[string]error{
		"replacing a file":  os.Rename(other, filepath.Join(view, "sub", "f")),
		"adding a file":     os.WriteFile(filepath.Join(view, "more"), nil, 0o600),
		"removing a file":   os.Remove(filepath.Join(view, "sub", "f")),
		"writing in a file": os.WriteFile(filepath.Join(view, "sub", "f"), nil, 0o600),
	} {
		if !errors.Is(change, fs.ErrPermission) {
			t.Errorf("%s: %v", what, change)
		}
	}
	if err := s.ViewTree(tree, view); err != nil {
		t.Errorf("a view that stands there: %v", err)
	}
	// Whoever gives themselves the permission can take a file away. The view gets it back.
	if err := errors.Join(os.Chmod(filepath.Join(view, "sub"), 0o755), os.Remove(filepath.Join(view, "sub", "f")), s.ViewTree(tree, view)); err != nil {
		t.Error(err)
	}
	if want := map[string]string{".": "directory", "sub": "directory", "sub/f": `file "right"`}; !maps.Equal(contents(t, view), want) {
		t.Errorf("the view has %v", contents(t, view))
	}
	if err := errors.Join(RemoveView(view), RemoveView(view)); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(filepath.Dir(view)); err != nil || len(left) != 0 {
		t.Errorf("beside a removed view: %v, %v", left, err)
	}
	for _, stands := range []error{os.WriteFile(view, nil, 0o600), errors.Join(os.Remove(view), os.Symlink(from, view))} {
		if stands != nil {
			t.Fatal(stands)
		}
		if err := s.ViewTree(tree, view); err == nil {
			t.Error("a file or a link was taken for a view")
		}
	}
}

// TestManyMakeOneView: each of them has the whole view, and nothing else stays beside it.
func TestManyMakeOneView(t *testing.T) {
	from := t.TempDir()
	for i := range 50 {
		if err := os.WriteFile(filepath.Join(from, fmt.Sprint(i)), []byte(fmt.Sprint(i)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := OpenStoreDir(t.TempDir())
	tree, err := s.PutTree(from, testTree)
	if err != nil {
		t.Fatal(err)
	}
	view := filepath.Join(t.TempDir(), "view")
	t.Cleanup(func() { _ = RemoveView(view) })
	var all sync.WaitGroup
	made := make([]os.FileInfo, 16)
	for i := range made {
		all.Go(func() {
			if err := s.ViewTree(tree, view); err != nil {
				t.Error(err)
			} else if got, err := os.ReadDir(view); err != nil || len(got) != 50 {
				t.Errorf("%d files, %v", len(got), err)
			} else if made[i], err = os.Stat(view); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	for _, one := range made {
		if !os.SameFile(one, made[0]) {
			t.Fatal("a view was taken away after somebody had it")
		}
	}
	if beside, err := os.ReadDir(filepath.Dir(view)); err != nil || len(beside) != 1 {
		t.Errorf("beside the view: %v, %v", beside, err)
	}
}

// TestAViewFollowsAMendedFile (D-STORE-3): after the store mended a damaged file, each view of the tree is made again,
// under whatever name. A reader that has the file open keeps what it opened. A view that is right stays as it is.
func TestAViewFollowsAMendedFile(t *testing.T) {
	from, beside := t.TempDir(), t.TempDir()
	if err := errors.Join(os.MkdirAll(filepath.Join(from, "sub"), 0o755), os.WriteFile(filepath.Join(from, "sub", "f"), []byte("right"), 0o600)); err != nil {
		t.Fatal(err)
	}
	mend := map[string]func(s *Store) (string, error){
		"PutBlob": func(s *Store) (string, error) { return s.PutBlob([]byte("right")) },
		"AddFile": func(s *Store) (string, error) {
			again := filepath.Join(beside, "again")
			if err := os.WriteFile(again, []byte("right"), 0o600); err != nil {
				return "", err
			}
			return s.AddFile(again, "")
		},
	}
	for way, mended := range mend {
		t.Run(way, func(t *testing.T) {
			s, above := OpenStoreDir(t.TempDir()), t.TempDir()
			tree, err := s.PutTree(from, testTree)
			if err != nil {
				t.Fatal(err)
			}
			views := []string{filepath.Join(above, "one"), filepath.Join(above, "two")}
			for _, view := range views {
				t.Cleanup(func() { _ = RemoveView(view) })
				if err := s.ViewTree(tree, view); err != nil {
					t.Fatal(err)
				}
			}
			made, err := os.Stat(views[0])
			if err != nil {
				t.Fatal(err)
			}
			if err := s.ViewTree(tree, views[0]); err != nil {
				t.Fatal(err)
			}
			if still, err := os.Stat(views[0]); err != nil || !os.SameFile(made, still) {
				t.Errorf("a view that is right was made again: %v", err)
			}
			dgst, _ := DigestOf([]byte("right"))
			blob, _ := s.BlobPath(dgst)
			damage(t, blob, []byte("wrong"))
			reader, err := os.Open(filepath.Join(views[0], "sub", "f"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reader.Close() }()
			if _, err := mended(s); err != nil {
				t.Fatal(err)
			}
			for _, view := range views {
				var all sync.WaitGroup
				for range 8 {
					all.Go(func() {
						if err := s.ViewTree(tree, view); err != nil {
							t.Error(err)
						} else if got, err := os.ReadFile(filepath.Join(view, "sub", "f")); err != nil || string(got) != "right" {
							t.Errorf("%s has %q, %v", filepath.Base(view), got, err)
						}
					})
				}
				all.Wait()
			}
			if got, err := io.ReadAll(reader); err != nil || string(got) != "wrong" {
				t.Errorf("the open file has %q, %v", got, err)
			}
			if left, err := os.ReadDir(above); err != nil || len(left) != len(views) {
				t.Errorf("beside the views: %v, %v", left, err)
			}
		})
	}
}
