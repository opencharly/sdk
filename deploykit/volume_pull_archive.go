package deploykit

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// volume_pull_archive.go — the `extract` arm of a url pull (D-PULL-1). The archive is fetched
// to one temp file outside the volume, its pinned digest verified, then unpacked with
// no-clobber per regular file: extraction only ever adds, never replaces. Links and special
// files are refused, because a pull adds regular files only and a link could escape the volume.

// extractURL fetches an archive to a temp file under LockRoot, verifies the pinned digest, and
// unpacks it into dir.
func (e *pullExecutor) extractURL(body io.Reader, rawURL, dir, wantSHA string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if err := os.MkdirAll(e.env.LockRoot, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", e.env.LockRoot, err)
	}
	tmp, err := os.CreateTemp(e.env.LockRoot, "pull-*.archive")
	if err != nil {
		return fmt.Errorf("create the archive temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), body); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("pull url %q: write the archive: %w", rawURL, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("pull url %q: close the archive: %w", rawURL, err)
	}
	if wantSHA != "" {
		got := hex.EncodeToString(h.Sum(nil))
		if !strings.EqualFold(got, wantSHA) {
			return fmt.Errorf("pull url %q: sha256 %s does not match the pinned %s", rawURL, got, wantSHA)
		}
	}
	added, err := extractArchive(name, dir)
	if err != nil {
		return fmt.Errorf("pull url %q: %w", rawURL, err)
	}
	e.env.Logf("pull url %s: %d file(s) extracted under %s", rawURL, added, dir)
	return nil
}

// extractArchive opens file, identifies its format from its own bytes, and unpacks regular
// files into dir, returning how many it added.
func extractArchive(file, dir string) (int, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, fmt.Errorf("open archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	var magic [4]byte
	n, err := io.ReadFull(f, magic[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return 0, fmt.Errorf("read archive header: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("rewind archive: %w", err)
	}
	switch {
	case n >= 4 && bytes.Equal(magic[:4], []byte("PK\x03\x04")):
		return extractZip(file, dir)
	case n >= 2 && magic[0] == 0x1f && magic[1] == 0x8b:
		return extractTarGz(file, dir)
	default:
		return extractTar(file, dir)
	}
}

func extractTarGz(file, dir string) (int, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, fmt.Errorf("open archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, fmt.Errorf("gunzip archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	return extractTarReader(tar.NewReader(gz), dir)
}

func extractTar(file, dir string) (int, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, fmt.Errorf("open archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	return extractTarReader(tar.NewReader(f), dir)
}

func extractTarReader(tr *tar.Reader, dir string) (int, error) {
	added := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return added, nil
		}
		if err != nil {
			return added, fmt.Errorf("read archive entry: %w", err)
		}
		dest, err := archiveDest(dir, hdr.Name)
		if err != nil {
			return added, err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return added, fmt.Errorf("create %s: %w", dest, err)
			}
		case tar.TypeReg:
			ok, err := placeArchiveReader(tr, dest, fs.FileMode(hdr.Mode).Perm())
			if err != nil {
				return added, err
			}
			if ok {
				added++
			}
		case tar.TypeSymlink, tar.TypeLink:
			return added, fmt.Errorf("archive entry %q is a link; a pull adds regular files only", hdr.Name)
		default:
			return added, fmt.Errorf("archive entry %q has unsupported type %d", hdr.Name, hdr.Typeflag)
		}
	}
}

func extractZip(file, dir string) (int, error) {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return 0, fmt.Errorf("open zip: %w", err)
	}
	defer func() { _ = zr.Close() }()
	added := 0
	for _, entry := range zr.File {
		dest, err := archiveDest(dir, entry.Name)
		if err != nil {
			return added, err
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return added, fmt.Errorf("create %s: %w", dest, err)
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return added, fmt.Errorf("zip entry %q is not a regular file; a pull adds regular files only", entry.Name)
		}
		rc, err := entry.Open()
		if err != nil {
			return added, fmt.Errorf("open zip entry %q: %w", entry.Name, err)
		}
		ok, err := placeArchiveReader(rc, dest, entry.Mode().Perm())
		_ = rc.Close()
		if err != nil {
			return added, err
		}
		if ok {
			added++
		}
	}
	return added, nil
}

// placeArchiveReader writes one extracted regular file without overwriting an existing one.
func placeArchiveReader(r io.Reader, dest string, mode fs.FileMode) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return false, fmt.Errorf("create %s: %w", filepath.Dir(dest), err)
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("create %s: %w", dest, err)
	}
	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		_ = os.Remove(dest)
		return false, fmt.Errorf("write %s: %w", dest, err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dest)
		return false, fmt.Errorf("close %s: %w", dest, err)
	}
	return true, nil
}

// archiveDest maps an archive entry name under dir, refusing an absolute name or one that
// escapes dir.
func archiveDest(dir, name string) (string, error) {
	rel := path.Clean(strings.TrimPrefix(name, "/"))
	if rel == "." || rel == "" {
		return dir, nil
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("archive entry %q escapes the destination", name)
	}
	dest := filepath.Join(dir, filepath.FromSlash(rel))
	if dest != dir && !strings.HasPrefix(dest, dir+string(os.PathSeparator)) {
		return "", fmt.Errorf("archive entry %q escapes the destination", name)
	}
	return dest, nil
}
