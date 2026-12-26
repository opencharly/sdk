// Package download fetches the file at a URL into the store, once.
//
// A file that a digest pins is never asked for again once the store has its content. For any other the store records
// what the URL gave (D-STORE-5), and the server is asked again only on a refresh, which transfers nothing when the
// file is still the same.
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
	// Logf reports each transfer; nil is silent.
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

// Get returns the digest of the file's blob in the store, and downloads the file where the store lacks it. It has read
// the content: a damaged file is ErrDamaged.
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
	entry, ok, err := store.LookupEntry(Key(req.URL))
	if err != nil {
		return "", false, err
	}
	pinned := pin(req)
	if pinned == "" {
		if !ok || req.Refresh {
			return "", false, nil
		}
		there, err := has(store, req, entry.Payload)
		return entry.Payload, there, err
	}
	if there, err := has(store, req, pinned); err != nil || !there {
		return "", false, err
	}
	if ok && entry.Payload == pinned {
		return pinned, true, nil
	}
	// The content came from elsewhere. This URL's entry keeps it from now on, unless a sweep has just taken it.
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

// ErrDamaged is the error of a stored file that has not the content of its digest any more.
var ErrDamaged = errors.New("the stored file is damaged; --refresh downloads it again")

// has reports whether the store has the file, and reads it to its end. On a refresh, a damaged file counts as none.
func has(store *storekit.Store, req Request, dgst string) (bool, error) {
	if ok, err := store.Intact(dgst); ok || err != nil || req.Refresh {
		return ok, err
	}
	// The file is damaged, or a sweep has taken it. While this process may store content, no sweep takes anything.
	release, err := store.Writing()
	if err != nil {
		return false, err
	}
	defer func() { _ = release() }()
	if !store.HasBlob(dgst) {
		return false, nil
	}
	ok, err := store.Intact(dgst)
	if err == nil && !ok {
		err = fmt.Errorf("%s: %w", req.URL, ErrDamaged)
	}
	return ok, err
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
	if path, ok := strings.CutPrefix(req.URL, "file://"); ok {
		return copyFile(store, req, part, path)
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

	switch resp.StatusCode {
	case http.StatusNotModified:
		return known, record(store, req.URL, known, validator)
	case http.StatusOK:
		if err := part.restart(validatorOf(resp)); err != nil {
			return "", err
		}
	case http.StatusPartialContent:
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", part.size)) {
			return "", errors.Join(fmt.Errorf("the server continued at another place: %s", resp.Header.Get("Content-Range")), part.remove())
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
	return finish(store, req, part)
}

// copyFile stores a file of this host as if it were downloaded.
func copyFile(store *storekit.Store, req Request, part *partial, path string) (string, error) {
	path, err := url.PathUnescape(path)
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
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
	entry, ok, err := store.LookupEntry(Key(req.URL))
	if err != nil || !ok || req.SHA256 != "" {
		return "", "", err
	}
	if there, err := has(store, req, entry.Payload); err != nil || !there {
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
// version it is a part of, so a file that changed on the server is never continued.
type partial struct {
	stem, path, validator string
	size                  int64
}

const partialSuffix = ".part"

func findPartial(address string) (*partial, error) {
	staging, err := storekit.StagingRoot()
	if err != nil {
		return nil, err
	}
	p := &partial{stem: filepath.Join(staging, "download-"+hash(address)[:32]+"-")}
	found, err := filepath.Glob(p.stem + "*" + partialSuffix)
	if err != nil {
		return nil, err
	}
	for _, path := range found {
		validator, err := hex.DecodeString(strings.TrimSuffix(strings.TrimPrefix(path, p.stem), partialSuffix))
		if err != nil || len(validator) == 0 {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		p.path, p.validator, p.size = path, string(validator), info.Size()
	}
	return p, nil
}

// maxValidator is the longest validator a file name can hold beside the rest.
const maxValidator = 90

// restart begins the file anew, as the version the validator names.
func (p *partial) restart(validator string) error {
	left, err := filepath.Glob(p.stem + "*" + partialSuffix)
	if err != nil {
		return err
	}
	for _, path := range left {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	p.validator, p.size = validator, 0
	name := validator
	if len(name) > maxValidator {
		name = ""
	}
	p.path = p.stem + hex.EncodeToString([]byte(name)) + partialSuffix
	return nil
}

func (p *partial) remove() error {
	if err := os.Remove(p.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (p *partial) append(body io.Reader) error {
	f, err := os.OpenFile(p.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, body)
	return errors.Join(err, f.Close())
}

// View returns a path with the content of a stored file, for a program that needs a file with a name: a hard link
// beside the store. The path holds the digest, so what stands there never changes.
func View(store *storekit.Store, dgst, ext string) (string, error) {
	dir, err := storekit.CacheSubdir("download")
	if err != nil {
		return "", err
	}
	blob, err := store.BlobPath(dgst)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, strings.TrimPrefix(dgst, "sha256:")+ext)
	if same, err := storekit.SameFile(blob, path); err == nil && same {
		return path, nil
	}
	return path, store.LinkBlob(dgst, path)
}
