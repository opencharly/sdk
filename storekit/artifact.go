package storekit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// MediaTypeArtifact is the media type of an artifact's entry: a tree whose files are an OCI Image Layout.
const MediaTypeArtifact = "application/vnd.opencharly.artifact.v1+json"

// ErrInvalidArtifact is the error of a directory that does not hold one whole artifact.
var ErrInvalidArtifact = errors.New("the directory holds no whole artifact")

// PutArtifact copies a built image or disk into the store, under a key the caller gives. The directory is an OCI
// Image Layout whose index names one artifact for one platform. The store takes in the whole artifact or nothing,
// and the first one of a key stays.
//
// The entry is a tree, so ViewTree makes the directory an engine reads, and DeleteEntry takes the artifact out
// of the index.
func (s *Store) PutArtifact(key, dir string) error {
	if key == "" {
		return errors.New("a store entry has a key")
	}
	from := OpenStoreDir(dir)
	desc, err := from.oneArtifact()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArtifact, err)
	}
	var blobs []stagedBlob
	defer func() {
		for _, blob := range blobs {
			blob.discard()
		}
	}()
	tree := TreeEntry{MediaType: MediaTypeArtifact, Files: map[string]TreeFile{}}
	var ours error // an error of the store, not of the directory
	err = from.walkImageGraph(desc.Digest, desc.MediaType, func(dgst string) error {
		src, err := from.openBlob(dgst)
		if err != nil {
			return err
		}
		defer func() { _ = src.Close() }()
		blob, err := s.stage(src, dgst, true)
		if err != nil {
			if !errors.Is(err, errOtherDigest) {
				ours = err
			}
			return err
		}
		blobs = append(blobs, blob)
		tree.Files[path.Join(blobDir, strings.Replace(dgst, ":", "/", 1))] = TreeFile{Digest: dgst, Mode: uint32(blobMode)}
		return nil
	})
	if ours != nil {
		return ours
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArtifact, err)
	}
	release, err := s.Writing()
	if err != nil {
		return err
	}
	defer func() { _ = release() }()
	for _, blob := range blobs {
		if err := blob.publish(); err != nil {
			return err
		}
	}
	index, err := json.Marshal(storeIndex{SchemaVersion: 2, MediaType: MediaTypeOCIIndex, Manifests: stripNamingAnnotations([]indexDescriptor{desc})})
	if err != nil {
		return err
	}
	for name, content := range map[string][]byte{indexFile: index, LayoutFile: []byte(layoutMarker)} {
		dgst, err := s.PutBlob(content)
		if err != nil {
			return err
		}
		tree.Files[name] = TreeFile{Digest: dgst, Mode: uint32(blobMode)}
	}
	entry := Entry{Key: key, MediaType: MediaTypeArtifact}
	if entry.Tree, err = s.putTree(tree); err != nil {
		return err
	}
	return s.changeIndex(context.Background(), func(idx *storeIndex) error {
		if idx.find(key) >= 0 {
			return nil
		}
		_, err := s.put(idx, entry)
		return err
	})
}

// oneArtifact is the descriptor of the one artifact a layout directory names. A link anywhere below the directory is
// an error.
func (s *Store) oneArtifact() (indexDescriptor, error) {
	var none indexDescriptor
	err := filepath.WalkDir(s.dir, func(at string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !d.Type().IsRegular() {
			return fmt.Errorf("%s is no file and no directory", at)
		}
		return err
	})
	if err != nil {
		return none, err
	}
	var layout struct {
		Version string `json:"imageLayoutVersion"`
	}
	if err := readJSONFile(filepath.Join(s.dir, LayoutFile), &layout); err != nil {
		return none, err
	}
	var idx storeIndex
	if err := readJSONFile(s.indexPath(), &idx); err != nil {
		return none, err
	}
	switch {
	case layout.Version != "1.0.0":
		return none, fmt.Errorf("an image layout of the version %q", layout.Version)
	case idx.SchemaVersion != 2:
		return none, fmt.Errorf("an index of the schema version %d", idx.SchemaVersion)
	case len(idx.Manifests) != 1:
		return none, fmt.Errorf("the index names %d artifacts, not one", len(idx.Manifests))
	case idx.Manifests[0].MediaType != mediaTypeOCIManifest:
		return none, fmt.Errorf("the index names a %q, not the manifest of one platform", idx.Manifests[0].MediaType)
	}
	return idx.Manifests[0], nil
}

func readJSONFile(path string, into any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
