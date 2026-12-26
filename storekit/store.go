package storekit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Store is an OCI image layout: every cached item of charly, each once (D-STORE-3). It holds that layout and
// nothing else. A lock is held on the directory itself, and a view, a tree of hard links for a program that needs
// real files, stands beside the store.
type Store struct {
	dir string
}

// LayoutFile is the marker that makes a directory an OCI image layout, and therefore a store.
const LayoutFile = "oci-layout"

// layoutMarker is the `oci-layout` file's content: the image-layout version every reader of this
// marker agrees on.
const layoutMarker = `{"imageLayoutVersion":"1.0.0"}`

// blobDir is the content-addressed blob directory inside a store.
const blobDir = "blobs"

// indexFile is the index of the layout, with one descriptor for each entry.
const indexFile = "index.json"

// OpenStoreDir opens the store rooted at dir (an existing layout, or a path a pull will
// populate).
func OpenStoreDir(dir string) *Store { return &Store{dir: dir} }

// Open opens the store of this host.
func Open() (*Store, error) {
	dir, err := CacheSubdir(storeDirName)
	if err != nil {
		return nil, err
	}
	return OpenStoreDir(dir), nil
}

// Dir is the store's layout directory.
func (s *Store) Dir() string { return s.dir }

// indexPath is the store's `index.json`.
func (s *Store) indexPath() string { return filepath.Join(s.dir, indexFile) }

// EnsureLayout creates the layout's blob directory and its `oci-layout` marker, so the directory
// IS an OCI image layout, which an `oci-layout://` solve source requires. Idempotent: an existing marker is left untouched.
//
// A store populated only through `PutBlob` needs no marker (its index is what its readers read);
// a store another PROCESS must discover as a layout — the image store, handed to a build daemon
// as `--oci-layout <id>=<dir>` — does.
func (s *Store) EnsureLayout() error {
	if err := s.makeDirs(filepath.Join(s.dir, blobDir)); err != nil {
		return fmt.Errorf("prepare the store %s: %w", s.dir, err)
	}
	marker := filepath.Join(s.dir, LayoutFile)
	if _, err := os.Stat(marker); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect the store marker %s: %w", marker, err)
	}
	return writeFileAtomic(marker, []byte(layoutMarker))
}

// blobMode is the mode of every blob, and so of every view of one, which is the same inode. Nobody can write
// through a view, and a program can run from it. One content is one blob, so it cannot depend on the file the
// content came from.
const blobMode os.FileMode = 0o555

// blobPath is the on-disk path of a content-addressed blob. It validates the digest's SHAPE
// before building the path: a digest is a path element here, so a malformed one must not be
// able to escape `blobs/`.
func (s *Store) blobPath(dgst string) (string, error) {
	alg, hexPart, ok := strings.Cut(dgst, ":")
	if !ok || alg == "" || hexPart == "" {
		return "", fmt.Errorf("malformed digest %q", dgst)
	}
	// Both halves are PATH ELEMENTS, so neither may carry a separator, and a `..` in either would
	// walk out of `blobs/` — an archive whose member names are attacker-controlled reaches this
	// through `blobs/<alg>/<hex>`, which is why the check lives here rather than at that call site.
	if strings.ContainsAny(alg+hexPart, `/\`) ||
		strings.Contains(alg, "..") || strings.Contains(hexPart, "..") {
		return "", fmt.Errorf("malformed digest %q", dgst)
	}
	return filepath.Join(s.dir, blobDir, alg, hexPart), nil
}

// writeFileAtomic publishes data at dest through a UNIQUE temp file in dest's own directory, then
// renames. It is THE single atomic-write definition in this package — every buffered writer
// (PutBlob, upsertEntry, DeleteEntry, the layout marker, the image store's index) calls it, and
// every streaming writer calls it through copyFileAtomic — because the atomic write was previously
// duplicated and the fix for a real race landed in only one copy.
//
// A FIXED temp path is shared by construction: two writers of the same value (two puts of identical
// bytes, two PutEntry calls for the same key) write one temp file, the first rename consumes it, and
// the second rename fails with ENOENT — a spurious failure that looks like a filesystem fault and is
// really a naming collision. os.CreateTemp gives each writer its own name.
//
// The proof is deterministic and cheap, not load-dependent: N concurrent writers of the same value
// must all succeed, leave ONE item, and leave no temp file behind.
func writeFileAtomic(dest string, data []byte) error {
	tmp, err := writeTemp(filepath.Dir(dest), bytes.NewReader(data), 0o600, false)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// writeTemp writes a stream to a new file in dir and returns its path. Nothing stays of a file that is not whole. A
// layer or a disk is often gigabytes, so nothing is held in memory. With durable, the file is on the disk before it
// has its place.
func writeTemp(dir string, src io.Reader, mode os.FileMode, durable bool) (string, error) {
	f, err := os.CreateTemp(dir, "*"+tempSuffix)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, src)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil && durable {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), nil
}

// tempSuffix ends the name of a file that has not its place yet.
const tempSuffix = ".tmp"

// BlobPath returns the store's path for a content-addressed blob, so a caller can ASSERT that a view
// shares the store's bytes (`SameFile(store.BlobPath(d), viewPath)`) instead of trusting it.
//
// There is deliberately NO ChmodBlob: every blob has blobMode, and a view shares it.
func (s *Store) BlobPath(dgst string) (string, error) { return s.blobPath(dgst) }

// HasBlob reports whether the store already holds a blob by digest — the primitive every
// caller needs BEFORE it does any work: a digest that is present is never fetched, copied or
// rebuilt.
func (s *Store) HasBlob(dgst string) bool {
	p, err := s.blobPath(dgst)
	if err != nil {
		return false
	}
	st, err := os.Lstat(p)
	return err == nil && st.Mode().IsRegular()
}

// openBlob opens the file of a blob. A directory or a link in its place is no blob.
func (s *Store) openBlob(dgst string) (*os.File, error) {
	path, err := s.blobPath(dgst)
	if err != nil {
		return nil, err
	}
	switch is, err := os.Lstat(path); {
	case err != nil:
		return nil, err
	case !is.Mode().IsRegular():
		return nil, fmt.Errorf("%s is no file", path)
	}
	return os.Open(path)
}

// ReadBlob returns a blob's bytes, VERIFIED against the digest they are addressed by. Content
// addressing is the point: it is what makes a store entry immutable and a cache hit safe.
func (s *Store) ReadBlob(dgst string) ([]byte, error) {
	f, err := s.openBlob(dgst)
	if err != nil {
		return nil, fmt.Errorf("read blob %s: %w", dgst, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read blob %s: %w", dgst, err)
	}
	got, err := DigestOf(data)
	if err != nil {
		return nil, err
	}
	if got != dgst {
		return nil, fmt.Errorf("blob %s does not match its content address (got %s)", dgst, got)
	}
	return data, nil
}

// PutBlob writes bytes into the store as a content-addressed blob and returns their digest. A blob that has the content
// of its digest is never touched again: link(2) creates it, and the first of several writers wins. A rename over it would
// let a concurrent link(2) or open(2) fail with ENOENT for a path that never stops existing. Only a damaged file is
// replaced so, because every read of it fails anyway.
func (s *Store) PutBlob(data []byte) (string, error) { return s.putStream(bytes.NewReader(data)) }

// putFile is PutBlob for the content of a file of any size. The file stays where it is.
func (s *Store) putFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return s.putStream(f)
}

func (s *Store) putStream(src io.ReadSeeker) (string, error) {
	dgst, err := digestOfStream(src)
	if err != nil {
		return "", err
	}
	if s.HasBlob(dgst) {
		if ok, err := s.Intact(dgst); err != nil || ok {
			return dgst, err
		}
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	next, err := s.stage(src, dgst, false)
	if err != nil {
		return "", err
	}
	return dgst, next.publish()
}

// stagedBlob is content that is whole and right, and has not its place in the store yet.
type stagedBlob struct{ tmp, path, digest string }

// errOtherDigest is the error of content that is not what its digest says.
var errOtherDigest = errors.New("the content has another digest")

// stage copies the content of a digest beside the blobs of the store. Every copy into the store is made here.
func (s *Store) stage(src io.Reader, dgst string, durable bool) (stagedBlob, error) {
	p, err := s.blobPath(dgst)
	if err != nil {
		return stagedBlob{}, err
	}
	if err := s.makeDirs(filepath.Dir(p)); err != nil {
		return stagedBlob{}, err
	}
	sum := sha256.New()
	tmp, err := writeTemp(filepath.Dir(p), io.TeeReader(src, sum), blobMode, durable)
	if err != nil {
		return stagedBlob{}, err
	}
	if got := sha256Address(sum.Sum(nil)); got != dgst {
		_ = os.Remove(tmp)
		return stagedBlob{}, fmt.Errorf("%w: %s, want %s", errOtherDigest, got, dgst)
	}
	return stagedBlob{tmp: tmp, path: p, digest: dgst}, nil
}

func (b stagedBlob) publish() error { return linkIntoStore(b.tmp, b.path, b.digest) }

func (b stagedBlob) discard() { _ = os.Remove(b.tmp) }

// makeDirs makes the directory dir of the store. Only the user can open the store: an image may hold what is nobody
// else's business.
func (s *Store) makeDirs(dir string) error {
	if err := os.MkdirAll(s.dir, privateDirMode); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o755)
}

// privateDirMode is the mode of the store's directory, and of each directory that has views.
const privateDirMode os.FileMode = 0o700

// linkIntoStore gives the finished file tmp the path p of its blob, and removes the name tmp. A blob that stands there
// with the content of its digest stays, a damaged one is replaced. A directory or a symlink there is an error.
func linkIntoStore(tmp, p, dgst string) error {
	defer func() { _ = os.Remove(tmp) }()
	lerr := os.Link(tmp, p)
	if !errors.Is(lerr, fs.ErrExist) {
		return lerr
	}
	if there, err := os.Lstat(p); err != nil || !there.Mode().IsRegular() {
		return errors.Join(lerr, err)
	}
	if ok, err := intact(p, dgst); err != nil || ok {
		return err
	}
	return os.Rename(tmp, p)
}

// Intact reports whether the store has a blob and the file of it has the content of its digest. It reads the whole
// file.
func (s *Store) Intact(dgst string) (bool, error) {
	f, err := s.openBlob(dgst)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	got, err := digestOfStream(f)
	return got == dgst, err
}

// intact reports whether the file at the path p has the content of the digest.
func intact(p, dgst string) (bool, error) {
	f, err := os.Open(p)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	got, err := digestOfStream(f)
	return got == dgst, err
}

// AddFile moves a finished file into the store as a blob and returns its digest. The file stands on the filesystem
// of the store, below StagingRoot, and nobody writes it any more: it becomes the blob, so a file of many gigabytes is
// read once and never copied. With want, a file of another digest is an error, and the store stays as it is.
func (s *Store) AddFile(path, want string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	dgst, err := digestOfStream(f)
	if err != nil {
		return "", err
	}
	if want != "" && dgst != want {
		return "", fmt.Errorf("the file has the digest %s, want %s", dgst, want)
	}
	blob, err := s.blobPath(dgst)
	if err != nil {
		return "", err
	}
	if err := f.Chmod(blobMode); err != nil {
		return "", err
	}
	if err := s.makeDirs(filepath.Dir(blob)); err != nil {
		return "", err
	}
	return dgst, linkIntoStore(path, blob, dgst)
}

// Blobs lists the digests the store holds, sorted. A blob is a regular file: a directory or a link is none.
func (s *Store) Blobs() ([]string, error) {
	var out []string
	algs, err := os.ReadDir(filepath.Join(s.dir, blobDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	for _, alg := range algs {
		if !alg.IsDir() {
			continue
		}
		ents, err := os.ReadDir(filepath.Join(s.dir, blobDir, alg.Name()))
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			if !e.Type().IsRegular() || strings.HasSuffix(e.Name(), tempSuffix) {
				continue
			}
			out = append(out, alg.Name()+":"+e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// LinkBlob materializes a VIEW of a stored blob at dest: a HARDLINK, never a copy.
//
// There is deliberately NO fallback. A copy would be a second set of bytes (the operator's
// mandate is "cached once"), and a cross-device fallback would hide a store that is not one
// filesystem — the single way the property could silently stop being true. A link failure is
// therefore a hard error that names the reason.
func (s *Store) LinkBlob(dgst, dest string) error {
	src, err := s.blobPath(dgst)
	if err != nil {
		return err
	}
	if !s.HasBlob(dgst) {
		return fmt.Errorf("blob %s is not in the store %s", dgst, s.dir)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Link(src, dest); err != nil {
		return fmt.Errorf("hardlink %s -> %s: %w (a view must share the store's bytes; a copy is not an option and there is no cross-device fallback)", src, dest, err)
	}
	return nil
}

// SameFile reports whether two paths are the same file — the measurable form of "the view and
// the blob are one set of bytes". A link is not the file it leads to. Callers ASSERT this rather than assuming it.
func SameFile(a, b string) (bool, error) {
	fa, err := os.Lstat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Lstat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(fa, fb), nil
}

// DigestOf renders the sha256 content address of a byte slice, in the `sha256:<hex>` form the
// store and the artifact annotations use.
func DigestOf(data []byte) (string, error) {
	sum := sha256.Sum256(data)
	return sha256Address(sum[:]), nil
}

// digestOfStream is DigestOf for content that does not have to fit into memory.
func digestOfStream(r io.Reader) (string, error) {
	sum := sha256.New()
	_, err := io.Copy(sum, r)
	return sha256Address(sum.Sum(nil)), err
}

func sha256Address(sum []byte) string {
	return "sha256:" + hex.EncodeToString(sum)
}
