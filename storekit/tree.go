package storekit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// tree.go — DIRECTORY payloads in the store.
//
// A cache payload is not always one file. A BuildKit cache export is a directory, a repo
// checkout is a tree, and a disk image is one large opaque file — so the store must express all
// three without a special case, and without ever keeping two copies of the bytes.
//
// The ENTRY MODEL is the OCI model and needs no exception: a payload is blobs, and a blob may
// carry any RFC 6838 media type. What a single-file entry cannot do is MATERIALIZE a directory
// — so a tree is stored as per-file blobs plus ONE manifest blob that names the tree's own
// media type, and its view is reconstructed as a tree of HARDLINKS. So the bytes
// of a directory are there once too:
//
//   - a TAR of the directory would be one blob, and extracting it would double the bytes on
//     disk (the tar plus the extracted tree) — right for a genuinely opaque payload, wrong for
//     a cache the consumer reads as a directory;
//   - per-file blobs plus hard-linked reconstruction store each file once and add only
//     directory entries, exactly like the single-file view.
//
// The manifest is itself a blob, so it is content-addressed and immutable like everything else,
// and it carries the tree's media type so a consumer knows what it holds without guessing.

// TreeFile is one file inside a stored tree.
type TreeFile struct {
	// Digest is the file's content address (its blob in this store).
	Digest string `json:"digest"`
	// Mode is the file's permission bits. It is recorded here because a blob
	// has one mode for all: in a view each file has blobMode.
	Mode uint32 `json:"mode"`
}

// TreeEntry is a stored directory payload: every file by content address, plus the media type
// that says what the tree IS (e.g. a BuildKit cache export, a repo view).
type TreeEntry struct {
	// MediaType is the tree's own RFC 6838 media type — never a bare "tar" by convention.
	MediaType string `json:"media_type"`
	// Files maps a slash-separated RELATIVE path to its blob and mode.
	Files map[string]TreeFile `json:"files"`
	// Links maps the path of a symlink to its target, as written.
	Links map[string]string `json:"links,omitempty"`
	// Dirs lists the empty directories.
	Dirs []string `json:"dirs,omitempty"`
}

// PutTree stores the files of a directory and a list of them, and returns the digest of the list, which goes into
// Entry.Tree. It makes no entry: until PutEntry a sweep may take all of it, so the caller holds Writing. A file that two
// trees have is stored once, and one that is there is written again only when it is damaged.
func (s *Store) PutTree(dir, mediaType string) (string, error) {
	if mediaType == "" {
		return "", fmt.Errorf("a stored tree must declare its media type")
	}
	entry := TreeEntry{MediaType: mediaType, Files: map[string]TreeFile{}, Links: map[string]string{}}
	err := filepath.WalkDir(dir, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, at)
		if err != nil {
			return err
		}
		return s.addToTree(&entry, at, filepath.ToSlash(rel), d)
	})
	if err != nil {
		return "", fmt.Errorf("store tree %s: %w", dir, err)
	}
	return s.putTree(entry)
}

func (s *Store) putTree(entry TreeEntry) (string, error) {
	desc, err := s.putJSON(entry.MediaType, entry)
	return desc.Digest, err
}

// addToTree adds what stands at the path at, which the tree names rel. A symlink is kept as it is written
// and never followed.
func (s *Store) addToTree(entry *TreeEntry, at, rel string, d fs.DirEntry) error {
	switch {
	case d.IsDir():
		below, err := os.ReadDir(at)
		if err == nil && len(below) == 0 {
			entry.Dirs = append(entry.Dirs, rel)
		}
		return err
	case d.Type()&fs.ModeSymlink != 0:
		target, err := os.Readlink(at)
		entry.Links[rel] = target
		return err
	case !d.Type().IsRegular():
		return fmt.Errorf("%s is no file, directory or symlink", rel)
	}
	info, err := d.Info()
	if err != nil {
		return err
	}
	dgst, err := s.putFile(at)
	if err != nil {
		return err
	}
	entry.Files[rel] = TreeFile{Digest: dgst, Mode: uint32(info.Mode().Perm())}
	return nil
}

// ReadTree reads the list of a tree by its digest, which is the Tree of an entry.
func (s *Store) ReadTree(entryDigest string) (*TreeEntry, error) {
	raw, err := s.ReadBlob(entryDigest)
	if err != nil {
		return nil, err
	}
	var entry TreeEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, fmt.Errorf("parse tree entry %s: %w", entryDigest, err)
	}
	if entry.MediaType == "" {
		return nil, fmt.Errorf("tree entry %s declares no media type", entryDigest)
	}
	return &entry, nil
}

// IntactTree is Intact for a tree: its list and each of its files.
func (s *Store) IntactTree(entryDigest string) (bool, error) {
	if ok, err := s.Intact(entryDigest); err != nil || !ok {
		return false, err
	}
	entry, err := s.ReadTree(entryDigest)
	if err != nil {
		return false, err
	}
	for _, file := range entry.Files {
		if ok, err := s.Intact(file.Digest); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// MaterializeTree reconstructs a stored tree at dest, a new or an empty directory. Its files are HARDLINKS to
// the store's blobs, so they have blobMode, and its directories have no write permission: a view has what the entry has.
// RemoveView deletes it. The file set is created deterministically (paths sorted) so a
// partial failure is reproducible rather than order-dependent.
func (s *Store) MaterializeTree(entryDigest, dest string) error {
	entry, err := s.ReadTree(entryDigest)
	if err != nil {
		return err
	}
	if err := entry.contained(); err != nil {
		return fmt.Errorf("tree entry %s: %w", entryDigest, err)
	}
	// A link that already stands there could lead a file out of the view.
	if there, err := os.ReadDir(dest); len(there) != 0 {
		return fmt.Errorf("materialize %s: %s is not empty", entryDigest, dest)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, rel := range entry.Dirs {
		if err := os.MkdirAll(filepath.Join(dest, filepath.FromSlash(rel)), 0o755); err != nil {
			return err
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(entry.Files)) {
		if err := s.linkTreeFile(entry.Files[rel].Digest, filepath.Join(dest, filepath.FromSlash(rel))); err != nil {
			return fmt.Errorf("materialize %s: %w", rel, err)
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(entry.Links)) {
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(entry.Links[rel], target); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dest, 0o755); err != nil { // a tree without a file
		return err
	}
	return chmodDirs(dest, viewDirMode)
}

// linkTreeFile makes one file of a view that nobody has yet.
func (s *Store) linkTreeFile(dgst, at string) error {
	if !s.HasBlob(dgst) {
		return fmt.Errorf("blob %s is not in the store %s", dgst, s.dir)
	}
	blob, err := s.blobPath(dgst)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		return err
	}
	return os.Link(blob, at)
}

// viewDirMode is the mode of every directory of a view.
const viewDirMode os.FileMode = 0o555

// chmodDirs gives every directory at and below dir the mode. It reads a directory after it has its mode.
func chmodDirs(dir string, mode os.FileMode) error {
	return filepath.WalkDir(dir, func(at string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		return os.Chmod(at, mode)
	})
}

// unfinishedView begins the name of a view that is not whole yet, or that is being replaced. It stands beside its place,
// because a directory without write permission cannot move into another one.
const unfinishedView = ".next-"

// ViewTree makes the view of a stored tree at the path view, unless it stands there. It appears whole, so several
// charly may ask for one view at once. A view with another file than the store has is made again: the store made
// that content anew, as it does with a damaged file, and the view still has the old one. Who has a file of that view open reads the old one to its end.
// Anything at that path that is no directory is an error.
func (s *Store) ViewTree(entryDigest, view string) error {
	entry, err := s.ReadTree(entryDigest)
	if err != nil {
		return err
	}
	if ok, err := s.shows(view, entry); err != nil || ok {
		return err
	}
	above := filepath.Dir(view)
	if err := os.MkdirAll(above, privateDirMode); err != nil {
		return err
	}
	// The views of one directory are made one after the other, so nobody takes a view away that another charly has just
	// made. The store is free meanwhile: a tree can have many files.
	release, err := lockDir(context.Background(), above, syscall.LOCK_EX)
	if err != nil {
		return fmt.Errorf("make a view: %w", err)
	}
	defer func() { _ = release() }()
	if ok, err := s.shows(view, entry); err != nil || ok {
		return err
	}
	// Under the lock nobody else makes a view, so this is what a killed process left. It keeps space in use.
	there, err := os.ReadDir(above)
	if err != nil {
		return err
	}
	for _, left := range there {
		if !strings.HasPrefix(left.Name(), unfinishedView) {
			continue
		}
		if err := RemoveView(filepath.Join(above, left.Name())); err != nil {
			return err
		}
	}
	work, err := os.MkdirTemp(above, unfinishedView)
	if err != nil {
		return err
	}
	old := work + ".old"
	defer func() { _ = errors.Join(RemoveView(work), RemoveView(old)) }()
	if err := s.MaterializeTree(entryDigest, work); err != nil {
		return err
	}
	if err := os.Rename(view, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(work, view)
}

// shows reports whether the directory view has the files the store has of the tree. It compares the files, not what
// they contain: a view has no write permission, so another file there means that the store has made that
// content anew since.
func (s *Store) shows(view string, entry *TreeEntry) (bool, error) {
	if there, err := os.Lstat(view); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	} else if !there.IsDir() {
		return false, fmt.Errorf("the view %s is no directory", view)
	}
	for rel, file := range entry.Files {
		blob, err := s.blobPath(file.Digest)
		if err != nil {
			return false, err
		}
		if same, err := SameFile(filepath.Join(view, filepath.FromSlash(rel)), blob); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		} else if !same {
			return false, nil
		}
	}
	return true, nil
}

// RemoveView deletes a view. It takes nothing from the store. A view that is not there is no error.
func RemoveView(view string) error {
	if there, err := os.Lstat(view); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if there.IsDir() {
		if err := chmodDirs(view, 0o755); err != nil {
			return err
		}
	}
	return os.RemoveAll(view)
}

// contained refuses a stored path, which is data, that leads out of the view: by itself, or through a link
// of the tree.
func (e *TreeEntry) contained() error {
	for rel := range e.paths() {
		if rel != path.Clean(rel) || !filepath.IsLocal(filepath.FromSlash(rel)) {
			return fmt.Errorf("an unsafe path %q", rel)
		}
		for above := path.Dir(rel); above != "."; above = path.Dir(above) {
			if _, link := e.Links[above]; link {
				return fmt.Errorf("an unsafe path %q, below the link %q", rel, above)
			}
		}
	}
	return nil
}

// paths is every path the tree names.
func (e *TreeEntry) paths() iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, all := range []iter.Seq[string]{maps.Keys(e.Files), maps.Keys(e.Links), slices.Values(e.Dirs)} {
			for rel := range all {
				if !yield(rel) {
					return
				}
			}
		}
	}
}
