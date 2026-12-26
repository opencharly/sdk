package storekit

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"sync"
	"time"
)

// layoutLockWait bounds the wait for each lock on a directory. The one of the index is held for a change of the
// index and for the sweep of one blob, the one of the directory of a view while ViewTree makes a view. Who stores
// something large may hold the one of the blobs for longer: a sweep then answers with ErrBusy.
const layoutLockWait = 30 * time.Second

// AnnotationRefName is the annotation of the image spec that names what a descriptor of an index points at. The
// store writes the key of an entry into it, so an OCI tool finds an entry by its key.
const AnnotationRefName = "org.opencontainers.image.ref.name"

// AnnotationCreated dates an entry: when it was made, or when its source last gave this answer.
const AnnotationCreated = "org.opencontainers.image.created"

const (
	// MediaTypeOCIIndex is the media type of an image index, the form of a store's index.json.
	MediaTypeOCIIndex = "application/vnd.oci.image.index.v1+json"
	// MediaTypeRecord is the media type of an entry's config blob, which holds what the writer recorded.
	MediaTypeRecord = "application/vnd.opencharly.entry.v1+json"
	// MediaTypeTree is the media type of a tree's first layer, which says where each of its files stands.
	MediaTypeTree = "application/vnd.opencharly.tree.v1+json"

	mediaTypeOCIManifest = "application/vnd.oci.image.manifest.v1+json"
	mediaTypeFile        = "application/octet-stream"
)

// Entry is what the store holds under one key: a single file (Payload) or a tree of files (Tree), one of the
// two.
//
// On disk it is an OCI image manifest. Its layers are the files, those of a tree after the list of them, and its
// config blob is the record: the key and the annotations, with every time among them, so none is part of the content
// (D-STORE-6). A payload that is an image is a manifest or an index already, so that is the entry, and it has no
// record: what is to be recorded of an image is an entry beside it.
type Entry struct {
	// Key is what the entry is found by: a digest of the inputs, known before the content exists, or the digest of an
	// image. KeyOf makes the first form. Two keys may have the same content, which is then stored once.
	Key string
	// MediaType says what the content is.
	MediaType string
	// Payload is the digest of the single file, or of the manifest or the index of an image.
	Payload string
	// Tree is the digest PutTree returned.
	Tree string
	// Annotations is what else the writer records.
	Annotations map[string]string
}

// KeyOf is the key of an entry of a kind: a digest of all its inputs (D-LAW-7), such as the address of a download. It
// shows no name, so who makes the entry records one in its annotations.
func KeyOf(kind string, inputs ...string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", inputs)) // quoted, so each input ends where it does
	return kind + "/" + hex.EncodeToString(sum[:])
}

type entryRecord struct {
	Key         string            `json:"key"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type entryManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType"`
	Config        indexDescriptor   `json:"config"`
	Layers        []indexDescriptor `json:"layers"`
}

// indexDescriptor is an OCI descriptor.
type indexDescriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	// ArtifactType is the media type of an entry's content. An image's own manifest has none here.
	ArtifactType string            `json:"artifactType,omitempty"`
	Annotations  map[string]string `json:"annotations,omitempty"`
	// Platform is the one of an image's manifest, kept as it is.
	Platform json.RawMessage `json:"platform,omitempty"`
}

type storeIndex struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType,omitempty"`
	Manifests     []indexDescriptor `json:"manifests"`
}

// PutEntry stores an entry under its key and returns the digest of its manifest, which for an image is its own. An entry that had the key
// before loses it; its content stays until a sweep finds that no entry has it. Who stores content for an entry calls
// Writing before.
func (s *Store) PutEntry(e Entry) (string, error) {
	if err := e.check(); err != nil {
		return "", err
	}
	var manifest string
	err := s.changeIndex(context.Background(), func(idx *storeIndex) (err error) {
		manifest, err = s.put(idx, e)
		return err
	})
	return manifest, err
}

func (e Entry) check() error {
	switch {
	case e.Key == "":
		return errors.New("a store entry has a key")
	case e.MediaType == "":
		return fmt.Errorf("entry %q has no media type", e.Key)
	case (e.Payload == "") == (e.Tree == ""):
		return fmt.Errorf("entry %q has either a payload or a tree", e.Key)
	case isImageMediaType(e.MediaType) && len(e.Annotations) > 0:
		return fmt.Errorf("entry %q is an image, which has no record", e.Key)
	}
	return nil
}

// put gives the key of an entry to it. The caller holds the lock of the index, which a sweep takes as well, so
// each file it checks stays there. Of an image that is the manifest or the index only: checkImage checks the rest.
func (s *Store) put(idx *storeIndex, e Entry) (manifest string, err error) {
	desc, err := s.describe(e)
	if err != nil {
		return "", fmt.Errorf("entry %q: %w", e.Key, err)
	}
	if at := idx.find(e.Key); at >= 0 {
		idx.Manifests[at] = desc
	} else {
		idx.Manifests = append(idx.Manifests, desc)
	}
	return desc.Digest, nil
}

// changeIndex reads the index, lets change edit it, and replaces the file. All writers take turns, so none
// drops what another wrote in between.
func (s *Store) changeIndex(ctx context.Context, change func(idx *storeIndex) error) error {
	release, err := s.lockLayout(ctx)
	if err != nil {
		return fmt.Errorf("lock the store index: %w", err)
	}
	defer func() { _ = release() }()
	read, err := s.readIndex()
	if err != nil {
		return err
	}
	idx := storeIndex{SchemaVersion: 2, MediaType: MediaTypeOCIIndex, Manifests: slices.Clone(read.Manifests)}
	if err := change(&idx); err != nil {
		return err
	}
	raw, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	if err := s.EnsureLayout(); err != nil {
		return err
	}
	return s.replaceFile(s.indexPath(), raw)
}

func (idx *storeIndex) find(key string) int {
	return slices.IndexFunc(idx.Manifests, func(d indexDescriptor) bool { return d.key() == key })
}

func (d indexDescriptor) key() string { return d.Annotations[AnnotationRefName] }

// describe returns the descriptor that names an entry. It writes the entry's manifest and record first, except for an
// image, which is its own manifest and has no record.
func (s *Store) describe(e Entry) (indexDescriptor, error) {
	named := map[string]string{AnnotationRefName: e.Key}
	if isImageMediaType(e.MediaType) {
		desc, err := s.descriptor(e.MediaType, e.Payload)
		desc.Annotations = named
		return desc, err
	}
	manifest := entryManifest{SchemaVersion: 2, MediaType: mediaTypeOCIManifest, ArtifactType: e.MediaType}
	var err error
	if manifest.Layers, err = s.layers(e); err != nil {
		return indexDescriptor{}, err
	}
	if manifest.Config, err = s.putJSON(MediaTypeRecord, entryRecord{Key: e.Key, Annotations: e.Annotations}); err != nil {
		return indexDescriptor{}, err
	}
	desc, err := s.putJSON(mediaTypeOCIManifest, manifest)
	desc.ArtifactType, desc.Annotations = e.MediaType, named
	return desc, err
}

// layers returns the files of an entry. The first layer of a tree is its list, and each content follows once.
func (s *Store) layers(e Entry) ([]indexDescriptor, error) {
	if e.Payload != "" {
		payload, err := s.descriptor(e.MediaType, e.Payload)
		return []indexDescriptor{payload}, err
	}
	tree, err := s.ReadTree(e.Tree)
	if err != nil {
		return nil, err
	}
	list, err := s.descriptor(MediaTypeTree, e.Tree)
	if err != nil {
		return nil, err
	}
	digests := make([]string, 0, len(tree.Files))
	for _, f := range tree.Files {
		digests = append(digests, f.Digest)
	}
	slices.Sort(digests)
	out := []indexDescriptor{list}
	for _, dgst := range slices.Compact(digests) {
		file, err := s.descriptor(mediaTypeFile, dgst)
		if err != nil {
			return nil, err
		}
		out = append(out, file)
	}
	return out, nil
}

// descriptor describes a blob the store has.
func (s *Store) descriptor(mediaType, dgst string) (indexDescriptor, error) {
	path, err := s.blobPath(dgst)
	if err != nil {
		return indexDescriptor{}, err
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return indexDescriptor{}, fmt.Errorf("%s is not in the store", dgst)
	case err != nil:
		return indexDescriptor{}, err
	case !info.Mode().IsRegular():
		return indexDescriptor{}, fmt.Errorf("%s is no file", path)
	}
	return indexDescriptor{MediaType: mediaType, Digest: dgst, Size: info.Size()}, nil
}

func (s *Store) putJSON(mediaType string, v any) (indexDescriptor, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return indexDescriptor{}, err
	}
	dgst, err := s.PutBlob(raw)
	return indexDescriptor{MediaType: mediaType, Digest: dgst, Size: int64(len(raw))}, err
}

// entry reads what a descriptor of the index names.
func (s *Store) entry(d indexDescriptor) (*Entry, error) {
	if d.ArtifactType == "" {
		return &Entry{Key: d.key(), MediaType: d.MediaType, Payload: d.Digest}, nil
	}
	var manifest entryManifest
	if err := s.readJSON(d.Digest, &manifest); err != nil {
		return nil, fmt.Errorf("the entry %q: %w", d.key(), err)
	}
	if len(manifest.Layers) == 0 {
		return nil, fmt.Errorf("the entry %q has no content", d.key())
	}
	var record entryRecord
	if err := s.readJSON(manifest.Config.Digest, &record); err != nil {
		return nil, fmt.Errorf("the record of the entry %q: %w", d.key(), err)
	}
	e := &Entry{Key: record.Key, MediaType: manifest.ArtifactType, Annotations: record.Annotations}
	if first := manifest.Layers[0]; first.MediaType == MediaTypeTree {
		e.Tree = first.Digest
	} else {
		e.Payload = first.Digest
	}
	return e, nil
}

func (s *Store) readJSON(dgst string, into any) error {
	raw, err := s.ReadBlob(dgst)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// LookupEntry finds the entry of a key. It reads the index, the entry's manifest and its record, and none of its
// files; of an image it reads the index only. ErrDamaged says that the manifest or the record is damaged or lost:
// PutEntry makes them again.
func (s *Store) LookupEntry(key string) (e *Entry, ok bool, err error) {
	err = s.Settled(func() error {
		e, ok = nil, false
		idx, err := s.readIndex()
		if err != nil {
			return err
		}
		if at, there := idx.at[key]; there {
			e, err = s.entry(idx.Manifests[at])
			ok = err == nil
		}
		return err
	})
	return e, ok, err
}

// Settled runs a read that begins at the index, such as a lookup and the reading of what it found, and takes no lock
// (D-STORE-3). While it runs, another process may give the key a new entry, and a sweep may take what the old one had.
// Then the index is another one, so what the read answered with ErrDamaged says nothing, and it runs again. In a store
// that others change all the time, the read that ends after more than 30 seconds is the last one, and its answer counts.
func (s *Store) Settled(read func() error) error { return s.settledWithin(read, layoutLockWait) }

func (s *Store) settledWithin(read func() error, wait time.Duration) error {
	for began := time.Now(); ; {
		before, err := s.readIndex()
		if err != nil {
			return err
		}
		damaged := read()
		if !errors.Is(damaged, ErrDamaged) || time.Since(began) > wait {
			return damaged
		}
		now, err := os.Stat(s.indexPath())
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if same := err == nil && before.is(now); same || err != nil && before.info == nil {
			return damaged
		}
	}
}

// ReadEntry is LookupEntry for a key that has to exist.
func (s *Store) ReadEntry(key string) (*Entry, error) {
	e, ok, err := s.LookupEntry(key)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("the store %s has no entry %q", s.dir, key)
	}
	return e, nil
}

// Entries returns every entry, sorted by key.
func (s *Store) Entries() (out []Entry, err error) {
	err = s.Settled(func() error {
		idx, err := s.readIndex()
		if err != nil {
			return err
		}
		out = make([]Entry, 0, len(idx.Manifests))
		for _, d := range idx.Manifests {
			e, err := s.entry(d)
			if err != nil {
				return err
			}
			out = append(out, *e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b Entry) int { return cmp.Compare(a.Key, b.Key) })
	return out, nil
}

// readIndexFile is an index.json as it was read. It is open for as long as it is known, so no other file gets its
// inode.
type readIndexFile struct {
	storeIndex
	at   map[string]int
	file *os.File
	info fs.FileInfo
}

// is says whether a file is still the index that was read. The store replaces the file; another OCI tool may write
// into it. It is false for a store that had no index.
func (idx *readIndexFile) is(now fs.FileInfo) bool {
	return idx.info != nil && os.SameFile(idx.info, now) && idx.info.Size() == now.Size() && idx.info.ModTime().Equal(now.ModTime())
}

// indexes has the last index read of each store, by its path. A lookup reads the file only when it is another one.
var indexes sync.Map

func (s *Store) readIndex() (*readIndexFile, error) {
	path := s.indexPath()
	now, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &readIndexFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	if known, ok := indexes.Load(path); ok {
		if known := known.(*readIndexFile); known.is(now) {
			return known, nil
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	idx, err := parseIndex(file)
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("read the store index %s: %w", path, err)
	}
	if old, ok := indexes.Swap(path, idx); ok {
		_ = old.(*readIndexFile).file.Close() // it was open so that no other file could take its inode
	}
	return idx, nil
}

func parseIndex(file *os.File) (*readIndexFile, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	idx := &readIndexFile{file: file, info: info}
	if err := json.Unmarshal(raw, &idx.storeIndex); err != nil {
		return nil, err
	}
	idx.at = make(map[string]int, len(idx.Manifests))
	for i, d := range idx.Manifests {
		idx.at[d.key()] = i
	}
	return idx, nil
}
