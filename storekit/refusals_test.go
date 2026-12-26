package storekit

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWhatTheStoreRefuses: each refusal says why, and leaves the index as it was.
func TestWhatTheStoreRefuses(t *testing.T) {
	ctx := t.Context()
	marshal := func(v any) []byte {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	archive := func(members map[string][]byte) string {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for name, data := range members {
			if err := tarFile(tw, name, bytes.NewReader(data), int64(len(data))); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "a.tar")
		if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	named := []indexDescriptor{{MediaType: mediaTypeOCIManifest, Digest: "sha256:" + strings.Repeat("a", 64), Annotations: map[string]string{AnnotationImageName: "o/i:1"}}}

	for name, c := range map[string]struct {
		want string
		do   func(s *Store) error
	}{
		"an artifact without a key": {"has a key", func(s *Store) error {
			dir, _ := layoutOf(t, "layer")
			return s.PutArtifact("", dir)
		}},
		"an image without a reference": {"no reference", func(s *Store) error {
			parts := newImageParts(t, "layer")
			_, err := s.Images().Add(writeImageArchive(t, filepath.Join(t.TempDir(), "a.tar"), "o/i:1", parts, true), " ")
			return err
		}},
		"an archive without an index": {"carries no index.json", func(s *Store) error {
			_, err := s.Images().Add(archive(map[string][]byte{LayoutFile: []byte(layoutMarker)}), "o/i:1")
			return err
		}},
		"an archive without an image": {"no image manifest", func(s *Store) error {
			_, err := s.Images().Add(archive(map[string][]byte{indexFile: marshal(storeIndex{SchemaVersion: 2})}), "o/i:1")
			return err
		}},
		"an archive with a blob of no digest": {"not a content-addressed blob path", func(s *Store) error {
			_, err := s.Images().Add(archive(map[string][]byte{indexFile: marshal(storeIndex{SchemaVersion: 2, Manifests: named}), blobDir + "/stray": nil}), "o/i:1")
			return err
		}},
		"an index published without a reference": {"invalid reference", func(s *Store) error {
			_, err := s.Images().PublishIndex(ctx, stored(t, s, "{}"), " ")
			return err
		}},
		"an index published under two lines": {"invalid reference", func(s *Store) error {
			_, err := s.Images().PublishIndex(ctx, stored(t, s, "{}"), "o/i:1\no/i:2")
			return err
		}},
		"an index that names nothing": {"nonempty", func(s *Store) error {
			_, err := s.Images().PublishIndex(ctx, stored(t, s, string(marshal(storeIndex{SchemaVersion: 2}))), "o/i:1")
			return err
		}},
		"an image with a damaged layer": {"does not match its content address", func(s *Store) error {
			parts := newImageParts(t, "layer")
			var layer string
			for _, part := range [][]byte{parts.config, parts.manifest, parts.layer} {
				layer = stored(t, s, string(part))
			}
			index := stored(t, s, string(marshal(storeIndex{SchemaVersion: 2, Manifests: []indexDescriptor{{MediaType: mediaTypeOCIManifest, Digest: parts.digest}}})))
			damage(t, mustBlobPath(t, s, layer), []byte("other"))
			_, err := s.Images().PublishIndex(ctx, index, "o/i:1")
			return err
		}},
		"a tree without a type": {"must declare its media type", func(s *Store) error {
			_, err := s.PutTree(t.TempDir(), "")
			return err
		}},
		"a list of a tree without a type": {"declares no media type", func(s *Store) error {
			_, err := s.PutEntry(Entry{Key: "k", MediaType: MediaTypeTree, Tree: stored(t, s, "{}")})
			return err
		}},
		"a view of a tree whose file is lost": {"is not in the store", func(s *Store) error {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "f"), []byte("content"), 0o600); err != nil {
				t.Fatal(err)
			}
			tree, err := s.PutTree(dir, MediaTypeTree)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(mustBlobPath(t, s, stored(t, s, "content"))); err != nil {
				t.Fatal(err)
			}
			return s.ViewTree(tree, filepath.Join(t.TempDir(), "view"))
		}},
		"an entry that is not there": {"has no entry", func(s *Store) error {
			_, err := s.ReadEntry("k")
			return err
		}},
	} {
		s := OpenStoreDir(filepath.Join(t.TempDir(), "store"))
		if err := c.do(s); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error with %q", name, err, c.want)
		}
		if entries, err := s.Entries(); err != nil || len(entries) != 0 {
			t.Errorf("%s: the store has %+v, %v", name, entries, err)
		}
	}
}

// TestAnEntryOfNothingIsRefused: another program wrote a manifest without a layer into the index.
func TestAnEntryOfNothingIsRefused(t *testing.T) {
	s := newTestStore(t)
	manifest, err := json.Marshal(entryManifest{SchemaVersion: 2, MediaType: mediaTypeOCIManifest, ArtifactType: MediaTypeRecord})
	if err != nil {
		t.Fatal(err)
	}
	dgst := stored(t, s, string(manifest))
	if err := s.changeIndex(t.Context(), func(idx *storeIndex) error {
		idx.Manifests = append(idx.Manifests, indexDescriptor{MediaType: mediaTypeOCIManifest, Digest: dgst, ArtifactType: MediaTypeRecord, Annotations: map[string]string{AnnotationRefName: "k"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if e, ok, err := s.LookupEntry("k"); err == nil || ok || !strings.Contains(err.Error(), "has no content") {
		t.Errorf("%+v, %t, %v", e, ok, err)
	}
}
