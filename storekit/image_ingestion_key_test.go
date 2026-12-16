package storekit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAddPinnedReturnsTheArtifactPublishedByThatCall(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	images, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}

	const ref = "example.invalid/fixture:published"
	first := newImageParts(t, "first publisher's image")
	export := writeImageArchive(t, filepath.Join(t.TempDir(), "first.oci"), ref, first, true)
	original, err := images.AddPinned(export, ref)
	if err != nil || original == "" || original == first.digest {
		t.Fatalf("AddPinned returned %q, %v; want the stored index key, not %q", original, err, first.digest)
	}

	// Retag via the old exported API: it must still publish and resolve exactly
	// as before. No calls on this path need the new return value.
	next := addImage(t, images, ref, "a different publisher's image")
	current, found, err := images.Lookup(ref)
	if err != nil || !found || current == original {
		t.Fatalf("latest ref did not move: key=%q found=%v err=%v", current, found, err)
	}
	for _, check := range []struct{ key, child string }{
		{original, first.digest},
		{current, next.digest},
	} {
		staged, err := images.ArchiveByDigest(check.key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Remove(staged); err != nil {
				t.Error(err)
			}
		})
		index, err := readArchiveIndex(staged)
		if err != nil {
			t.Fatal(err)
		}
		if len(index.Manifests) != 1 || index.Manifests[0].Digest != check.child {
			t.Fatalf("store key %s has descriptors %v; want child %s", check.key, index.Manifests, check.child)
		}
	}
}

func TestAddPinnedDoesNotReturnAKeyForARefusedExport(t *testing.T) {
	t.Setenv("CHARLY_CACHE_DIR", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	images, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	const ref = "example.invalid/fixture:unnamed"
	path := writeImageArchive(t, filepath.Join(t.TempDir(), "unnamed.oci"), ref, newImageParts(t, "invalid export"), false)
	if key, err := images.AddPinned(path, ref); err == nil || key != "" {
		t.Fatalf("unnamed export returned %q, %v; want no key and an error", key, err)
	}
	if key, found, err := images.Lookup(ref); err != nil || found || key != "" {
		t.Fatalf("refused ingest left a reference: %q %v %v", key, found, err)
	}
}
