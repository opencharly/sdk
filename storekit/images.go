package storekit

// A built image is an entry of the store (D-STORE-3). Its key is its own digest, so a rebuild is a new entry and
// the previous one stays until a sweep takes it. What a reference means is an entry of its own: its payload is the
// digest of the image, and its record has the time (D-STORE-5, D-STORE-6). So a reference that moves changes no
// image and no other reference.
//
// In an archive an image is named by `io.containerd.image.name`. An export of BuildKit writes the full reference
// there and only the tag into the ref.name annotation, and podman, docker and nerdctl read the reference from it.

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	// AnnotationImageName is the annotation that NAMES an image inside an OCI layout index, in an
	// archive that an engine writes or reads.
	AnnotationImageName = "io.containerd.image.name"

	// The OCI image media types the artifact graph is walked by, and the ones an entry's media
	// type may declare. The two INDEX types name a set of manifests; the two MANIFEST types name
	// a config plus layers. Anything else is an opaque leaf.
	mediaTypeDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	mediaTypeDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"

	mediaTypeReference = "application/vnd.opencharly.reference.v1"
	referencePrefix    = "image/"
)

// archiveEpoch is the modification time every member of a materialised archive carries. A fixed
// time is what makes two archives of one stored image the same bytes: the store's blobs are
// immutable, so the timestamps are the only thing that could differ per call.
var archiveEpoch = time.Unix(0, 0)

// ImageStore is the images of a store.
type ImageStore struct {
	store *Store
}

// Images returns the images of the store.
func (s *Store) Images() *ImageStore { return &ImageStore{store: s} }

// OpenImageStore opens the images of the store.
func OpenImageStore() (*ImageStore, error) {
	store, err := Open()
	if err != nil {
		return nil, err
	}
	return store.Images(), nil
}

// Store is the store the images are in.
func (s *ImageStore) Store() *Store { return s.store }

// isImageMediaType reports whether a media type names an OCI image manifest or index — the four
// structural types whose bytes this package may interpret. Anything else (a config, a layer, a
// cache payload) is an opaque leaf it must never parse.
func isImageMediaType(mediaType string) bool {
	switch mediaType {
	case MediaTypeOCIIndex, mediaTypeOCIManifest, mediaTypeDockerList, mediaTypeDockerManifest:
		return true
	default:
		return false
	}
}

// ImageReference is what a reference means: the image it was given to last, and when that was.
type ImageReference struct {
	Name   string
	Digest string
	Time   time.Time
}

// Lookup returns the digest of the image a reference means, if the store has that image.
func (s *ImageStore) Lookup(ref string) (digest string, ok bool, err error) {
	entry, found, err := s.store.LookupEntry(referencePrefix + ref)
	if err != nil || !found {
		return "", false, err
	}
	at, err := s.reference(*entry)
	if err != nil {
		return "", false, err
	}
	if _, ok, err = s.store.LookupEntry(at.Digest); err != nil || !ok {
		return "", false, err
	}
	return at.Digest, true, nil
}

// Has reports whether the store has the image a reference means.
func (s *ImageStore) Has(ref string) (bool, error) {
	_, ok, err := s.Lookup(ref)
	return ok, err
}

// References returns every reference to an image the store has, by name.
func (s *ImageStore) References() ([]ImageReference, error) {
	idx, err := s.store.readIndex()
	if err != nil {
		return nil, err
	}
	refs := []ImageReference{}
	for _, d := range idx.Manifests {
		if d.ArtifactType != mediaTypeReference {
			continue
		}
		entry, err := s.store.entry(d)
		if err != nil {
			return nil, err
		}
		ref, err := s.reference(*entry)
		if err != nil {
			return nil, err
		}
		if _, ok := idx.at[ref.Digest]; ok {
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, func(a, b ImageReference) int { return strings.Compare(a.Name, b.Name) })
	return refs, nil
}

func (s *ImageStore) reference(e Entry) (ImageReference, error) {
	digest, err := s.store.ReadBlob(e.Payload)
	if err != nil {
		return ImageReference{}, err
	}
	at, err := time.Parse(time.RFC3339, e.Annotations[AnnotationCreated])
	return ImageReference{Name: strings.TrimPrefix(e.Key, referencePrefix), Digest: string(digest), Time: at}, err
}

// Delete takes an image and every reference to it out of the index, and says whether it was there. Its files stay
// until a sweep, as with DeleteEntry.
func (s *ImageStore) Delete(digest string) (removed bool, err error) {
	refs, err := s.References()
	if err != nil {
		return false, err
	}
	for _, ref := range refs {
		if ref.Digest == digest {
			if _, err := s.store.DeleteEntry(referencePrefix + ref.Name); err != nil {
				return false, err
			}
		}
	}
	return s.store.DeleteEntry(digest)
}

// Add ingests an OCI image and returns the canonical StoreKit artifact
// key of that publication. The key identifies the stored index, not a child
// manifest or the current resolution of ref. A failed ingest returns no key.
func (s *ImageStore) Add(archivePath, ref string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		return "", errors.New("add an image to the store: it has no reference")
	}
	exported, err := readArchiveIndex(archivePath)
	if err != nil {
		return "", err
	}
	if len(exported.Manifests) == 0 {
		return "", fmt.Errorf("the OCI archive %s carries no image manifest", archivePath)
	}
	for i, d := range exported.Manifests {
		named := d.Annotations[AnnotationImageName]
		if named == "" {
			return "", fmt.Errorf("the OCI archive %s carries no %s annotation on manifest %d: an archive without it lands unaddressable", archivePath, AnnotationImageName, i)
		}
		if named != ref {
			return "", fmt.Errorf("the OCI archive %s names %q but is being added as %q: the entry's key IS the reference the image was built as", archivePath, named, ref)
		}
	}
	if err := s.copyArchiveBlobs(archivePath); err != nil {
		return "", err
	}

	// The PAYLOAD is the layout's entry point: the archive's `index.json`, stripped of the naming
	// and creation annotations the export carries for the engine. Its digest is the artifact's
	// content address, which is what the entry records as the resolution of ref.
	payload, err := json.Marshal(&storeIndex{
		SchemaVersion: 2,
		MediaType:     indexMediaType(exported),
		Manifests:     stripNamingAnnotations(exported.Manifests),
	})
	if err != nil {
		return "", fmt.Errorf("render the artifact index of %s: %w", ref, err)
	}
	payloadDigest, err := s.store.PutBlob(payload)
	if err != nil {
		return "", fmt.Errorf("publish the artifact index of %s: %w", ref, err)
	}
	if err := s.finalizeImage(context.Background(), payloadDigest, indexMediaType(exported), ref); err != nil {
		return "", fmt.Errorf("index %s in the store: %w", ref, err)
	}
	return payloadDigest, nil
}

// indexMediaType is the artifact's media type: what the archive's own index declares, defaulting
// to the OCI image index it is.
func indexMediaType(idx *storeIndex) string {
	if idx.MediaType != "" {
		return idx.MediaType
	}
	return MediaTypeOCIIndex
}

// stripNamingAnnotations returns the descriptors without the export's naming/creation
// annotations, so the stored payload holds no name and no timestamp (D-STORE-6) — the entry's key
// and payload already carry what a reader needs.
func stripNamingAnnotations(descs []indexDescriptor) []indexDescriptor {
	out := make([]indexDescriptor, len(descs))
	for i, d := range descs {
		annotations := make(map[string]string, len(d.Annotations))
		for k, v := range d.Annotations {
			switch k {
			case AnnotationImageName, AnnotationRefName, AnnotationCreated:
				continue
			}
			annotations[k] = v
		}
		if len(annotations) == 0 {
			annotations = nil
		}
		d.Annotations = annotations
		out[i] = d
	}
	return out
}

// Archive materialises ref as an OCI image archive in a NEW temporary file and returns its path.
// The file belongs to the CALLER, who removes it: an archive is as large as the image it carries,
// and only the consumer at the engine boundary knows when that load is done with it.
func (s *ImageStore) Archive(ref string) (string, error) {
	return stageImageArchive(ref, func(w io.Writer) error { return s.writeArchive(ref, w) })
}

// ArchiveByDigest is Archive for the image Lookup returned, also when ref means a later one by now: the archive
// names it ref.
func (s *ImageStore) ArchiveByDigest(digest, ref string) (string, error) {
	entry, found, err := s.store.LookupEntry(digest)
	if err != nil {
		return "", err
	}
	if !found || entry.Key != digest || entry.Payload != digest || !isImageMediaType(entry.MediaType) {
		return "", fmt.Errorf("the store holds no image artifact at %s", digest)
	}
	return stageImageArchive(digest, func(w io.Writer) error {
		return s.writeEntryArchive(ref, entry, w)
	})
}

func stageImageArchive(ref string, write func(io.Writer) error) (string, error) {
	staging, err := StagingRoot()
	if err != nil {
		return "", fmt.Errorf("stage an archive of %s: %w", ref, err)
	}
	f, err := os.CreateTemp(staging, "charly-image-*.oci")
	if err != nil {
		return "", fmt.Errorf("stage an archive of %s: %w", ref, err)
	}
	path := f.Name()
	if err := write(f); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("finish the OCI archive %s: %w", path, err)
	}
	return path, nil
}

// WriteArchive writes ref as an OCI image archive to w without staging a file.
// As with a failed write, a caller must discard the partial output on any error.
func (s *ImageStore) WriteArchive(ref string, w io.Writer) error { return s.writeArchive(ref, w) }

// writeArchive is the ONE archive writer: an `oci-layout` marker, an `index.json` naming the
// reference for the engine, and every blob the artifact reaches.
func (s *ImageStore) writeArchive(ref string, w io.Writer) error {
	digest, ok, err := s.Lookup(ref)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the store %s holds no image %q", s.store.dir, ref)
	}
	entry, err := s.store.ReadEntry(digest)
	if err != nil {
		return err
	}
	return s.writeEntryArchive(ref, entry, w)
}

func (s *ImageStore) writeEntryArchive(ref string, entry *Entry, w io.Writer) error {
	indexJSON, err := s.archiveIndex(ref, entry)
	if err != nil {
		return err
	}
	blobs, err := s.blobsOf(entry)
	if err != nil {
		return err
	}

	tw := tar.NewWriter(w)
	if err := tarFile(tw, LayoutFile, bytes.NewReader([]byte(layoutMarker)), int64(len(layoutMarker))); err != nil {
		return fmt.Errorf("write the %s marker into the archive of %s: %w", LayoutFile, ref, err)
	}
	if err := tarFile(tw, indexFile, bytes.NewReader(indexJSON), int64(len(indexJSON))); err != nil {
		return fmt.Errorf("write the %s of %s: %w", indexFile, ref, err)
	}
	for _, dgst := range blobs {
		name, err := s.blobMemberName(dgst)
		if err != nil {
			return err
		}
		path, err := s.store.blobPath(dgst)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("open blob %s for %s: %w", dgst, ref, err)
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close() // read-only open; the close error carries nothing
			return fmt.Errorf("size blob %s for %s: %w", dgst, ref, err)
		}
		// Verify the exact bytes being exported rather than only the file size.
		sum := sha256.New()
		werr := tarFile(tw, name, io.TeeReader(f, sum), info.Size())
		_ = f.Close() // read-only open; the close error carries nothing
		if werr != nil {
			return fmt.Errorf("write blob %s into the archive of %s: %w", dgst, ref, werr)
		}
		if actual := sha256Address(sum.Sum(nil)); actual != dgst {
			return fmt.Errorf("archive of %s: blob %s does not match its content address (got %s)", ref, dgst, actual)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("finish the archive of %s: %w", ref, err)
	}
	return nil
}

// archiveIndex re-reads the stored artifact index and re-applies the export annotation, which is
// what makes the archive addressable on load and what the payload deliberately does not carry.
func (s *ImageStore) archiveIndex(ref string, entry *Entry) ([]byte, error) {
	raw, err := s.store.ReadBlob(entry.Payload)
	if err != nil {
		return nil, fmt.Errorf("read the stored index of %s: %w", ref, err)
	}
	var idx storeIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse the stored index of %s: %w", ref, err)
	}
	for i := range idx.Manifests {
		if idx.Manifests[i].Annotations == nil {
			idx.Manifests[i].Annotations = map[string]string{}
		}
		idx.Manifests[i].Annotations[AnnotationImageName] = ref
	}
	idx.SchemaVersion = 2
	if idx.MediaType == "" {
		idx.MediaType = MediaTypeOCIIndex
	}
	out, err := json.Marshal(&idx)
	if err != nil {
		return nil, fmt.Errorf("render the archive index of %s: %w", ref, err)
	}
	return out, nil
}

// blobsOf returns every blob the entry's artifact reaches, sorted, excluding the entry's own
// payload when it IS the root document the archive writes as `index.json` (that member is written
// from the annotated copy, not from the stored bytes).
func (s *ImageStore) blobsOf(entry *Entry) ([]string, error) {
	raw, err := s.store.ReadBlob(entry.Payload)
	if err != nil {
		return nil, fmt.Errorf("read the stored index: %w", err)
	}
	var idx storeIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse the stored index: %w", err)
	}
	seen := make(map[string]bool, len(idx.Manifests))
	blobs := make([]string, 0, len(idx.Manifests))
	for _, d := range idx.Manifests {
		if err := s.store.walkImageGraph(d.Digest, d.MediaType, func(dgst string) error {
			if !seen[dgst] {
				seen[dgst] = true
				blobs = append(blobs, dgst)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	sort.Strings(blobs)
	return blobs, nil
}

// blobMemberName renders a digest's archive member name (`blobs/<alg>/<hex>`).
func (s *ImageStore) blobMemberName(dgst string) (string, error) {
	if _, err := s.store.blobPath(dgst); err != nil {
		return "", err
	}
	alg, hexPart, _ := strings.Cut(dgst, ":")
	return blobDir + "/" + alg + "/" + hexPart, nil
}

// tarFile appends one regular file to an archive, streaming size bytes from src.
func tarFile(tw *tar.Writer, name string, src io.Reader, size int64) error {
	hdr := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     name,
		Mode:     0o644,
		Size:     size,
		ModTime:  archiveEpoch,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	// tar.Writer refuses a stream that writes more or fewer than Size bytes, so a blob that
	// changed under us fails loudly here instead of producing a truncated image.
	_, err := io.Copy(tw, src)
	return err
}

// readArchiveIndex reads an OCI archive's `index.json` without rewriting the archive.
func readArchiveIndex(archivePath string) (*storeIndex, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("open the OCI archive %s: %w", archivePath, err)
	}
	defer func() { _ = f.Close() }() // read-only open; the close error carries nothing

	tr := tar.NewReader(f)
	for {
		hdr, rerr := tr.Next()
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return nil, fmt.Errorf("read the OCI archive %s: %w", archivePath, rerr)
		}
		if strings.TrimPrefix(hdr.Name, "./") != indexFile {
			continue
		}
		raw, rerr := io.ReadAll(tr)
		if rerr != nil {
			return nil, fmt.Errorf("read %s from %s: %w", indexFile, archivePath, rerr)
		}
		var idx storeIndex
		if uerr := json.Unmarshal(raw, &idx); uerr != nil {
			return nil, fmt.Errorf("parse %s from %s: %w", indexFile, archivePath, uerr)
		}
		return &idx, nil
	}
	return nil, fmt.Errorf("the OCI archive %s carries no %s", archivePath, indexFile)
}

// copyArchiveBlobs copies every `blobs/` member of an archive into the layout, SKIPPING a blob the
// store already holds (content-addressed bytes are the same bytes) and streaming each one that is
// new.
func (s *ImageStore) copyArchiveBlobs(archivePath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open the OCI archive %s: %w", archivePath, err)
	}
	defer func() { _ = f.Close() }() // read-only open; the close error carries nothing

	tr := tar.NewReader(f)
	for {
		hdr, rerr := tr.Next()
		if errors.Is(rerr, io.EOF) {
			return nil
		}
		if rerr != nil {
			return fmt.Errorf("read the OCI archive %s: %w", archivePath, rerr)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if !strings.HasPrefix(name, blobDir+"/") {
			continue
		}
		dest, perr := s.archiveBlobPath(name)
		if perr != nil {
			return fmt.Errorf("the OCI archive %s carries an unusable blob path: %w", archivePath, perr)
		}
		if _, serr := os.Stat(dest); serr == nil {
			continue
		} else if !errors.Is(serr, os.ErrNotExist) {
			return serr
		}
		if merr := os.MkdirAll(filepath.Dir(dest), 0o755); merr != nil {
			return merr
		}
		// STREAM the blob: a layer can be gigabytes, and the store must not hold one in memory.
		// Durable, because these bytes are the store's only copy of a built image.
		if werr := copyFileAtomic(dest, tr, blobMode, true); werr != nil {
			return fmt.Errorf("write blob %s: %w", name, werr)
		}
	}
}

// archiveBlobPath maps an archive member name (`blobs/<alg>/<hex>`) onto the store's own blob
// path. It goes through the ONE digest path builder, so a crafted archive cannot name a path that
// escapes `blobs/` — the member name is data, and the store never trusts it as a path.
func (s *ImageStore) archiveBlobPath(name string) (string, error) {
	rest, ok := strings.CutPrefix(name, blobDir+"/")
	if !ok {
		return "", fmt.Errorf("%q is not inside %s/", name, blobDir)
	}
	alg, hexPart, ok := strings.Cut(rest, "/")
	if !ok || alg == "" || hexPart == "" {
		return "", fmt.Errorf("%q is not a content-addressed blob path", name)
	}
	return s.store.blobPath(alg + ":" + hexPart)
}

// walkImageGraph calls visit for every blob the image at dgst reaches — the manifest or index
// itself first, then its config, its layers, and (for an index) each child manifest and its own
// graph — once per digest.
//
// ONE WALK, TWO CALLERS, because two walks would be two answers to "what does this image need":
//
//   - `ReachableBlobs` uses it so a sweep can never free a blob a live entry reaches
//     (D-STORE-7: "charly clean keeps what state references and evicts the rest");
//   - `Archive` uses it to decide what an archive must carry.
//
// A digest's media type decides whether its bytes are INTERPRETED at all: only the four image
// media types are parsed, and anything else — a config, a layer, an arbitrary cache payload — is
// an opaque leaf that is visited and never read. That is what keeps this store's image graph walk
// from ever misreading a cache store's JSON.
func (s *Store) walkImageGraph(dgst, mediaType string, visit func(dgst string) error) error {
	if dgst == "" {
		return fmt.Errorf("the store carries an image descriptor with no digest (media type %q)", mediaType)
	}
	return s.walkImage(dgst, mediaType, visit, make(map[string]bool))
}

// walkImage is walkImageGraph's recursion; seen makes it terminate on a cyclic or duplicated graph.
func (s *Store) walkImage(dgst, mediaType string, visit func(dgst string) error, seen map[string]bool) error {
	if seen[dgst] {
		return nil
	}
	seen[dgst] = true
	if err := visit(dgst); err != nil {
		return err
	}
	switch mediaType {
	case MediaTypeOCIIndex, mediaTypeDockerList:
		raw, err := s.ReadBlob(dgst)
		if err != nil {
			return err
		}
		var nested storeIndex
		if err := json.Unmarshal(raw, &nested); err != nil {
			return fmt.Errorf("parse the image index %s: %w", dgst, err)
		}
		for _, child := range nested.Manifests {
			if err := s.walkImage(child.Digest, child.MediaType, visit, seen); err != nil {
				return err
			}
		}
	case mediaTypeOCIManifest, mediaTypeDockerManifest:
		raw, err := s.ReadBlob(dgst)
		if err != nil {
			return err
		}
		var manifest struct {
			Config indexDescriptor   `json:"config"`
			Layers []indexDescriptor `json:"layers"`
		}
		if err := json.Unmarshal(raw, &manifest); err != nil {
			return fmt.Errorf("parse the image manifest %s: %w", dgst, err)
		}
		if err := s.walkImage(manifest.Config.Digest, manifest.Config.MediaType, visit, seen); err != nil {
			return err
		}
		for _, layer := range manifest.Layers {
			if err := s.walkImage(layer.Digest, layer.MediaType, visit, seen); err != nil {
				return err
			}
		}
	}
	return nil
}
