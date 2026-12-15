package storekit

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// OCI leaf verification is required even if a damaged blob has its original size.
func TestImageStoreArchiveRejectsSameSizeBlobCorruption(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contents func(imageParts) []byte
	}{
		{"config", func(p imageParts) []byte { return p.config }},
		{"layer", func(p imageParts) []byte { return p.layer }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
			images, err := OpenImageStore()
			if err != nil {
				t.Fatal(err)
			}
			ref := "example.invalid/fixture:latest"
			img := addImage(t, images, ref, "hello from a disposable fixture")
			contents := tc.contents(img)
			digest, err := DigestOf(contents)
			if err != nil {
				t.Fatal(err)
			}
			path, err := images.store.blobPath(digest)
			if err != nil {
				t.Fatal(err)
			}
			var sink bytes.Buffer
			if err := images.WriteArchive(ref, &sink); err != nil || sink.Len() == 0 {
				t.Fatalf("valid control got %d bytes, %v", sink.Len(), err)
			}
			sink.Reset()
			changed := append([]byte(nil), contents...)
			changed[len(changed)/2] ^= 1
			actual, err := DigestOf(changed)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, changed, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := images.WriteArchive(ref, &sink); err == nil || !strings.Contains(err.Error(), digest) || !strings.Contains(err.Error(), actual) {
				t.Errorf("WriteArchive got %v after writing %d bytes; want expected and actual digest", err, sink.Len())
			}
			if path, err := images.Archive(ref); err == nil || path != "" {
				t.Errorf("Archive got path=%v err=%v; want no usable staged archive", path, err)
			}
			staging, err := StagingRoot()
			if err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(staging)
			if err != nil || len(entries) != 0 {
				t.Errorf("failed Archive left staging: %v, %v", entries, err)
			}
		})
	}
}
