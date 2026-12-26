// Package download fetches the file at a URL into the store, once.
//
// A file that a digest pins is never asked for again once the store has its content. For any other the store records
// what the URL gave (D-STORE-5), and the server is asked again on a refresh, or when the store has lost the content. A
// refresh of a whole file transfers nothing when the server names its version and it is still the same, unless an
// unfinished download is left.
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/opencharly/sdk/storekit"
)

// MediaType is the media type of a download's entry.
const MediaType = "application/vnd.opencharly.download.v1"

const (
	// AnnotationURL records where the file came from.
	AnnotationURL = "ai.opencharly.download.url"
	// annotationValidator records what the server calls this version of the file: its ETag, or its time.
	annotationValidator = "ai.opencharly.download.validator"
)

// lockWait bounds the wait for another process that downloads the same file, which can have many gigabytes.
const lockWait = 6 * time.Hour

// Request is one file to have in the store.
type Request struct {
	URL string
	// SHA256 is the digest the file must have, in hex; empty where the author pinned none.
	SHA256 string
	// Secret is sent as a bearer credential.
	Secret string
	// Refresh asks the server again for a file no digest pins, and downloads a file again that is damaged in the store.
	Refresh bool
	// Logf reports each transfer from a server; nil is silent.
	Logf func(format string, args ...any)
}

// Key is the key of a URL's entry in the store.
func Key(address string) string { return "download/" + hash(address) }

// pin returns the digest the file must have, or nothing.
func pin(req Request) string {
	if req.SHA256 == "" {
		return ""
	}
	return "sha256:" + strings.ToLower(req.SHA256)
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Get returns the digest of the file's blob in the store. It downloads the file when the store lacks it, and on a
// refresh as Request.Refresh says. It has read the content: without a refresh, a damaged file is ErrDamaged.
func Get(ctx context.Context, store *storekit.Store, req Request) (string, error) {
	if dgst, ok, err := stored(store, req); ok || err != nil {
		return dgst, err
	}
	release, err := storekit.LockKey(Key(req.URL), lockWait)
	if err != nil {
		return "", err
	}
	defer func() { _ = release() }()
	// Another process may have downloaded it meanwhile.
	if dgst, ok, err := stored(store, req); ok || err != nil {
		return dgst, err
	}
	dgst, err := fetch(ctx, store, req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", req.URL, err)
	}
	return dgst, nil
}

// stored answers without the network.
func stored(store *storekit.Store, req Request) (string, bool, error) {
	pinned := pin(req)
	if pinned == "" {
		return recalled(store, req)
	}
	entry, ok, err := lookup(store, req)
	if err != nil {
		return "", false, err
	}
	if there, err := has(req, store.CheckBlob(pinned)); err != nil || !there {
		return "", false, err
	}
	if ok && entry.Payload == pinned {
		return pinned, true, nil
	}
	// The store has the content, but not from this URL. The URL's entry keeps it from now on, unless a sweep has just taken it.
	release, err := store.Writing()
	if err != nil {
		return "", false, err
	}
	defer func() { _ = release() }()
	if !store.HasBlob(pinned) {
		return "", false, nil
	}
	return pinned, true, record(store, req.URL, pinned, "")
}

// recalled finds the file that the entry of the URL has. On a refresh it finds none, so the server is asked.
func recalled(store *storekit.Store, req Request) (dgst string, there bool, err error) {
	if req.Refresh {
		return "", false, nil
	}
	err = store.Settled(func() error {
		dgst = ""
		entry, ok, err := lookup(store, req)
		if err != nil || !ok {
			return err
		}
		dgst = entry.Payload
		return store.CheckBlob(dgst)
	})
	if dgst == "" {
		return "", false, err
	}
	there, err = has(req, err)
	return dgst, there, err
}

// lookup finds the entry of the URL. On a refresh, a damaged entry counts as none.
func lookup(store *storekit.Store, req Request) (*storekit.Entry, bool, error) {
	entry, ok, err := store.LookupEntry(Key(req.URL))
	if errors.Is(err, storekit.ErrDamaged) {
		if req.Refresh {
			return nil, false, nil
		}
		err = fmt.Errorf("%s: %w: %w", req.URL, ErrDamaged, err)
	}
	return entry, ok, err
}

// ErrDamaged is the error of a stored file that has not the content of its digest any more, or whose entry is damaged.
var ErrDamaged = errors.New("the stored file is damaged; --refresh downloads it again")

// has reads the answer of Store.CheckBlob: whether the store has the file. A lost file is downloaded again, and a
// damaged one only on a refresh.
func has(req Request, checked error) (bool, error) {
	switch damaged := errors.Is(checked, storekit.ErrDamaged); {
	case errors.Is(checked, fs.ErrNotExist), damaged && req.Refresh:
		return false, nil
	case damaged:
		return false, fmt.Errorf("%s: %w", req.URL, ErrDamaged)
	}
	return checked == nil, checked
}

func record(store *storekit.Store, address, dgst, validator string) error {
	notes := map[string]string{AnnotationURL: address, storekit.AnnotationCreated: time.Now().UTC().Format(time.RFC3339)}
	if validator != "" {
		notes[annotationValidator] = validator
	}
	_, err := store.PutEntry(storekit.Entry{Key: Key(address), MediaType: MediaType, Payload: dgst, Annotations: notes})
	return err
}

func fetch(ctx context.Context, store *storekit.Store, req Request) (string, error) {
	part, err := findPartial(req.URL)
	if err != nil {
		return "", err
	}
	defer part.release()
	if address, err := url.Parse(req.URL); err != nil {
		return "", err
	} else if address.Scheme == "file" {
		return copyFile(store, req, part, address)
	}
	known, validator, err := recorded(store, req)
	if err != nil {
		return "", err
	}
	r, err := newRequest(ctx, req, part, validator)
	if err != nil {
		return "", err
	}
	// The client has no timeout, as a file can have many gigabytes: the context ends a download.
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	whole := int64(-1) // the size of the file, which only a partial answer sets
	switch resp.StatusCode {
	case http.StatusNotModified:
		return known, record(store, req.URL, known, validator)
	case http.StatusOK:
		if err := part.restart(validatorOf(resp)); err != nil {
			return "", err
		}
	case http.StatusPartialContent:
		// The answer may end before the file does. Without the size nobody could tell, so that is refused as well.
		var from, to int64
		if n, _ := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes %d-%d/%d", &from, &to, &whole); n != 3 || from != part.size {
			return "", errors.Join(fmt.Errorf("the server did not continue at byte %d of a file of known size: %q", part.size, resp.Header.Get("Content-Range")), part.remove())
		}
	case http.StatusRequestedRangeNotSatisfiable:
		// The whole file is there already when it ends where the partial one does.
		if resp.Header.Get("Content-Range") != fmt.Sprintf("bytes */%d", part.size) {
			return "", errors.Join(fmt.Errorf("the server refused to continue: %s", resp.Status), part.remove())
		}
		return finish(store, req, part)
	default:
		return "", errors.New(resp.Status)
	}
	if req.Logf != nil {
		req.Logf("downloading %s, from byte %d, %d bytes", req.URL, part.size, resp.ContentLength)
	}
	if err := part.append(resp.Body); err != nil {
		return "", err
	}
	if is, err := os.Stat(part.path); err != nil {
		return "", err
	} else if whole >= 0 && is.Size() > whole {
		return "", errors.Join(fmt.Errorf("the server sent more than the %d bytes of the file", whole), part.remove())
	} else if whole >= 0 && is.Size() < whole {
		return "", fmt.Errorf("%d of %d bytes are there; the next download continues", is.Size(), whole)
	}
	return finish(store, req, part)
}

// copyFile stores a file of this host as if it were downloaded.
func copyFile(store *storekit.Store, req Request, part *partial, address *url.URL) (string, error) {
	if address.Host != "" && address.Host != "localhost" {
		return "", fmt.Errorf("a file of the host %s is not reachable by a file URL", address.Host)
	}
	f, err := os.Open(address.Path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if err := part.restart(""); err != nil {
		return "", err
	}
	if err := part.append(f); err != nil {
		return "", err
	}
	return finish(store, req, part)
}

// recorded returns what the store has of a file that is refreshed, and what the server called it.
func recorded(store *storekit.Store, req Request) (dgst, validator string, err error) {
	entry, ok, err := lookup(store, req)
	if err != nil || !ok || req.SHA256 != "" {
		return "", "", err
	}
	if there, err := has(req, store.CheckBlob(entry.Payload)); err != nil || !there {
		return "", "", err
	}
	return entry.Payload, entry.Annotations[annotationValidator], nil
}

// newRequest asks for the rest of a partial file, or else for the file if it is another than the one known.
func newRequest(ctx context.Context, req Request, part *partial, known string) (*http.Request, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return nil, err
	}
	// The digest is that of the file, not of a compressed form of it.
	r.Header.Set("Accept-Encoding", "identity")
	if req.Secret != "" {
		r.Header.Set("Authorization", "Bearer "+req.Secret)
	}
	switch {
	case part.size > 0:
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-", part.size))
		r.Header.Set("If-Range", part.validator)
	case strings.HasPrefix(known, `"`):
		r.Header.Set("If-None-Match", known)
	case known != "":
		r.Header.Set("If-Modified-Since", known)
	}
	return r, nil
}

// validatorOf returns the server's name of this version of the file: a strong ETag, or its time of change.
func validatorOf(resp *http.Response) string {
	if tag := resp.Header.Get("ETag"); strings.HasPrefix(tag, `"`) {
		return tag
	}
	return resp.Header.Get("Last-Modified")
}

func finish(store *storekit.Store, req Request, part *partial) (string, error) {
	release, err := store.Writing()
	if err != nil {
		return "", err
	}
	defer func() { _ = release() }()
	dgst, err := store.AddFile(part.path, pin(req))
	if err != nil {
		return "", errors.Join(err, part.remove())
	}
	return dgst, record(store, req.URL, dgst, part.validator)
}

// partial is a file that is still being written, below the staging directory. Its name holds the validator of the
// version it is a part of, so a file that changed on the server is never continued. One without a validator, or with
// one too long for a name, is not continued at all.
//
// One process at a time has a partial file, by a lock on the file. LockKey does not say enough: its lock is below the
// runtime root, and a process with another runtime root downloads the same URL beside this one, into a file of its own.
type partial struct {
	staging, stem, path, validator string
	size                           int64
	held                           *os.File
}

const partialSuffix = ".part"

// findPartial returns what a download that ended early left of the file, if nobody else continues it.
func findPartial(address string) (*partial, error) {
	staging, err := storekit.StagingRoot()
	if err != nil {
		return nil, err
	}
	p := &partial{staging: staging, stem: filepath.Join(staging, "download-"+hash(address)[:32]+"-")}
	found, err := p.left()
	if err != nil {
		return nil, err
	}
	for _, path := range found {
		named, _, _ := strings.Cut(strings.TrimPrefix(path, p.stem), "-")
		validator, err := hex.DecodeString(named)
		if err != nil || len(validator) == 0 {
			continue
		}
		held, size, err := hold(path)
		if err != nil {
			return nil, err
		}
		if held != nil {
			p.path, p.validator, p.size, p.held = path, string(validator), size, held
			return p, nil
		}
	}
	return p, nil
}

// left lists the partial files of the URL.
func (p *partial) left() ([]string, error) {
	there, err := os.ReadDir(p.staging)
	var out []string
	for _, file := range there {
		if path := filepath.Join(p.staging, file.Name()); strings.HasPrefix(path, p.stem) && strings.HasSuffix(path, partialSuffix) {
			out = append(out, path)
		}
	}
	return out, err
}

// hold takes the lock of a partial file. It returns no file when another process has it, or has just finished it.
func hold(path string) (*os.File, int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	drop := func(err error) (*os.File, int64, error) { return nil, 0, errors.Join(err, f.Close()) }
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return drop(nil)
	} else if err != nil {
		return drop(fmt.Errorf("lock %s: %w", path, err))
	}
	is, err := f.Stat()
	if err != nil {
		return drop(err)
	}
	there, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !os.SameFile(is, there) {
		return drop(nil)
	}
	if err != nil {
		return drop(err)
	}
	return f, is.Size(), nil
}

// release lets another process continue the file.
func (p *partial) release() {
	if p.held != nil {
		_ = p.held.Close()
		p.held = nil
	}
}

// maxValidator is the longest validator that goes into the name of a partial file, so the name stays below the 255 bytes
// a file system takes.
const maxValidator = 90

// restart begins the file anew, as the version the validator names. It removes what earlier downloads left of the URL,
// except what another process has open.
func (p *partial) restart(validator string) error {
	p.release()
	left, err := p.left()
	if err != nil {
		return err
	}
	for _, path := range left {
		held, _, err := hold(path)
		if err != nil {
			return err
		}
		if held != nil {
			if err := errors.Join(os.Remove(path), held.Close()); err != nil {
				return err
			}
		}
	}
	// The file gets the name that others look for only when it is locked.
	f, err := os.CreateTemp(p.staging, "new-*")
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if p.held, p.size, err = hold(f.Name()); err != nil {
		return err
	}
	name := validator
	if len(name) > maxValidator {
		name = ""
	}
	p.validator = validator
	p.path = p.stem + hex.EncodeToString([]byte(name)) + "-" + filepath.Base(f.Name()) + partialSuffix
	if err := os.Rename(f.Name(), p.path); err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

func (p *partial) remove() error {
	if err := os.Remove(p.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (p *partial) append(body io.Reader) error {
	f, err := os.OpenFile(p.path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, body)
	return errors.Join(err, f.Close())
}

// View returns a path with the content of a stored file, for a program that needs a file with a name: a hard link
// beside the store. The path holds the digest, so it never stands for another content.
func View(store *storekit.Store, dgst, ext string) (string, error) {
	dir, err := storekit.CacheSubdir("download")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, strings.TrimPrefix(dgst, "sha256:")+ext)
	return path, store.LinkBlob(dgst, path)
}
