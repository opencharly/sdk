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
// nothing else. The locks are held on its directories, so there is no lock file, and a view, a tree of hard links for a program that needs
// real files, stands beside the store.
type Store struct {
	dir string
	// runtime is the runtime root of the locks, empty for that of this host.
	runtime string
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

// OpenStoreDir opens the store rooted at dir (an existing layout, or a path that becomes one with the
// first write).
func OpenStoreDir(dir string) *Store { return &Store{dir: dir} }

// OpenIn opens the store that lives under a cache root, with its locks below a runtime root. It reads no root of
// the environment, so it serves a caller that has none and asks core for both (D-PROTO-24). Both are absolute.
func OpenIn(cacheRoot, runtimeRoot string) (*Store, error) {
	if !filepath.IsAbs(cacheRoot) || !filepath.IsAbs(runtimeRoot) {
		return nil, fmt.Errorf("open a store: the cache root %q and the runtime root %q are not both absolute", cacheRoot, runtimeRoot)
	}
	return &Store{dir: filepath.Join(cacheRoot, storeDirName), runtime: runtimeRoot}, nil
}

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

// EnsureLayout creates the layout's blob directory and its `oci-layout` marker. An existing marker is left untouched.
//
// Every change of the index calls it, so a store with an entry is a layout that other OCI tools can open, as an
// `oci-layout://` solve source has to be.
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
	return s.replaceFile(marker, []byte(layoutMarker))
}

// blobMode is the mode of every blob, and so of every view of one, which is the same inode. It gives nobody
// the permission to write through a view, and a program can run from it. One content is one blob, so it cannot depend on the file the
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

// Staging returns the directory beside the store for what has not its place yet, and creates it. For the store of this
// host it is StagingRoot. What a killed process leaves there is no part of the store, and `charly clean` may evict it.
func (s *Store) Staging() (string, error) {
	dir := filepath.Join(filepath.Dir(s.dir), stagingDirName)
	return dir, os.MkdirAll(dir, privateDirMode)
}

// replaceFile gives the file dest of the store its content. A reader finds the content from before or the new one,
// never a part, and several writers at once do not meet, because each has a temporary file of its own. The content is on
// the disk before the name is, so that holds after a power loss as well: without its index, a store has no entry.
func (s *Store) replaceFile(dest string, data []byte) error {
	tmp, err := s.writeTemp(bytes.NewReader(data), 0o600, true)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// writeTemp writes a stream to a new file beside the store and returns its path. Nothing stays of a file that is not whole. A
// layer or a disk is often gigabytes, so nothing is held in memory. With durable, the file is on the disk before it
// has its place.
func (s *Store) writeTemp(src io.Reader, mode os.FileMode, durable bool) (string, error) {
	dir, err := s.Staging()
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "blob-*")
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

// BlobPath returns the store's path for a content-addressed blob, so a caller can ASSERT that a view
// shares the store's bytes (`SameFile(store.BlobPath(d), viewPath)`) instead of trusting it.
//
// Every blob has blobMode, and a view shares it, so nothing changes the mode of one blob.
func (s *Store) BlobPath(dgst string) (string, error) { return s.blobPath(dgst) }

// HasBlob reports whether the store has a file for a digest. It does not read the file: Intact says whether its
// content is right.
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

// lost makes the error of a file that is not there an ErrDamaged too.
func lost(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	return err
}

// ErrDamaged is the error of a blob whose file has not the content of its digest any more, or is not there. Storing the content again mends the file.
var ErrDamaged = errors.New("the file in the store is damaged or lost")

// ReadBlob returns a blob's bytes, VERIFIED against the digest they are addressed by: ErrDamaged when they differ, or when it is not there. Content
// addressing is the point: it is what makes a store entry immutable and a cache hit safe.
func (s *Store) ReadBlob(dgst string) ([]byte, error) {
	f, err := s.openBlob(dgst)
	if err != nil {
		return nil, fmt.Errorf("read blob %s: %w", dgst, lost(err))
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
		return nil, fmt.Errorf("blob %s does not match its content address (got %s): %w", dgst, got, ErrDamaged)
	}
	return data, nil
}

// PutBlob writes bytes into the store as a content-addressed blob and returns their digest. A blob that has the content
// of its digest is never touched again: link(2) creates it, and the first of several writers wins. A rename over it would
// let a concurrent link(2) fail with ENOENT for a path that never stops existing. Only a damaged file is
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
type stagedBlob struct {
	store       *Store
	tmp, digest string
}

// errOtherDigest is the error of content that is not what its digest says.
var errOtherDigest = errors.New("the content has another digest")

// stage copies the content of a digest into the staging directory beside the store. Every copy into the store is made here.
func (s *Store) stage(src io.Reader, dgst string, durable bool) (stagedBlob, error) {
	p, err := s.blobPath(dgst)
	if err != nil {
		return stagedBlob{}, err
	}
	if err := s.makeDirs(filepath.Dir(p)); err != nil {
		return stagedBlob{}, err
	}
	sum := sha256.New()
	tmp, err := s.writeTemp(io.TeeReader(src, sum), blobMode, durable)
	if err != nil {
		return stagedBlob{}, err
	}
	if got := sha256Address(sum.Sum(nil)); got != dgst {
		_ = os.Remove(tmp)
		return stagedBlob{}, fmt.Errorf("%w: %s, want %s", errOtherDigest, got, dgst)
	}
	return stagedBlob{store: s, tmp: tmp, digest: dgst}, nil
}

func (b stagedBlob) publish() error { return b.store.linkIntoStore(b.tmp, b.digest) }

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

// linkIntoStore gives the finished file tmp the path of its blob, and removes the name tmp. A blob that stands there
// with the content of its digest stays, a damaged one is replaced. A directory or a symlink there is an error.
func (s *Store) linkIntoStore(tmp, dgst string) error {
	defer func() { _ = os.Remove(tmp) }()
	p, err := s.blobPath(dgst)
	if err != nil {
		return err
	}
	if err := os.Link(tmp, p); !errors.Is(err, fs.ErrExist) {
		return err
	}
	if ok, err := s.Intact(dgst); err != nil || ok {
		return err
	}
	return os.Rename(tmp, p)
}

// CheckBlob reads the file of a blob to its end. The error is ErrDamaged when the file has not the content of its digest,
// and also fs.ErrNotExist when there is no file.
func (s *Store) CheckBlob(dgst string) error {
	f, err := s.openBlob(dgst)
	if err != nil {
		return fmt.Errorf("check blob %s: %w", dgst, lost(err))
	}
	defer func() { _ = f.Close() }()
	got, err := digestOfStream(f)
	if err == nil && got != dgst {
		err = fmt.Errorf("the content is %s: %w", got, ErrDamaged)
	}
	if err != nil {
		return fmt.Errorf("check blob %s: %w", dgst, err)
	}
	return nil
}

// Intact reports whether the store has a blob and the file of it has the content of its digest. It reads the whole
// file.
func (s *Store) Intact(dgst string) (bool, error) {
	err := s.CheckBlob(dgst)
	if errors.Is(err, ErrDamaged) {
		return false, nil
	}
	return err == nil, err
}

// AddFile moves a finished file into the store as a blob and returns its digest. The file stands on the filesystem
// of the store, below StagingRoot, and nobody writes it any more: it becomes the blob, or goes when the store has the content already, so a file of many gigabytes is
// read once and never copied. A link to a file is refused. With want, a file of another digest is an error, and the
// store stays as it is.
func (s *Store) AddFile(path, want string) (string, error) {
	if is, err := os.Lstat(path); err != nil {
		return "", err
	} else if !is.Mode().IsRegular() {
		return "", fmt.Errorf("%s is no file", path)
	}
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
	return dgst, s.linkIntoStore(path, dgst)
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
			if e.Type().IsRegular() {
				out = append(out, alg.Name()+":"+e.Name())
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// LinkBlob makes the view of one file at the path dest: a hard link to the blob, never a copy, so its bytes are on the
// disk once. Where no hard link is possible, as on another filesystem, that is an error. A file or a link at dest is replaced
// in one step, so many may ask for one view at once, and a program always finds a whole file there.
func (s *Store) LinkBlob(dgst, dest string) error {
	src, err := s.blobPath(dgst)
	if err != nil {
		return err
	}
	if !s.HasBlob(dgst) {
		return fmt.Errorf("blob %s is not in the store %s", dgst, s.dir)
	}
	if same, err := SameFile(src, dest); err == nil && same {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), privateDirMode); err != nil {
		return err
	}
	staging, err := s.Staging()
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(staging, "view-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	next := filepath.Join(work, "file")
	if err := os.Link(src, next); err != nil {
		return err
	}
	return os.Rename(next, dest)
}

// SameFile reports whether two paths are the same file — the measurable form of "the view and
// the blob are one set of bytes". A link is not the file it leads to.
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
// store uses.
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
