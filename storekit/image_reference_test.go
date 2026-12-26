package storekit

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func names(t *testing.T, s *ImageStore) []string {
	t.Helper()
	refs, err := s.References()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		out = append(out, ref.Name)
	}
	return out
}

func imageStore(t *testing.T) *ImageStore {
	t.Helper()
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	images, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	return images
}

func means(t *testing.T, s *ImageStore, ref string) string {
	t.Helper()
	digest, ok, err := s.Lookup(ref)
	if err != nil || !ok {
		t.Fatalf("%s means %q, %t, %v", ref, digest, ok, err)
	}
	return digest
}

// TestAReferenceIsItsOwnEntry: one image under two references is stored once, and what happens to one reference
// changes neither the image nor the other reference (D-STORE-3, D-STORE-5, D-STORE-6).
func TestAReferenceIsItsOwnEntry(t *testing.T) {
	images := imageStore(t)
	const moves, stays = "o/i:main", "o/i:1"
	parts := newImageParts(t, "same")
	for _, ref := range []string{moves, stays} {
		if _, err := images.Add(writeImageArchive(t, filepath.Join(t.TempDir(), "a.tar"), ref, parts, true), ref); err != nil {
			t.Fatal(err)
		}
	}
	first := means(t, images, moves)
	if got := means(t, images, stays); got != first {
		t.Errorf("the same image is stored as %s and %s", first, got)
	}
	idx, err := images.store.readIndex()
	if err != nil {
		t.Fatal(err)
	}
	unmoved := idx.Manifests[idx.at[referenceKey(stays)]].Digest
	image, err := images.store.ReadBlob(first)
	if err != nil {
		t.Fatal(err)
	}

	addImage(t, images, moves, "other")
	second := means(t, images, moves)
	if idx, err = images.store.readIndex(); err != nil {
		t.Fatal(err)
	}
	if second == first || means(t, images, stays) != first || idx.Manifests[idx.at[referenceKey(stays)]].Digest != unmoved {
		t.Errorf("after a build, %s means %s and %s means %s", moves, second, stays, means(t, images, stays))
	}
	if after, err := images.store.ReadBlob(first); err != nil || !slices.Equal(after, image) || !slices.Contains(keysOf(idx), first) {
		t.Errorf("the first image changed: %v", err)
	}

	// The reference moves back when the first image is built again: it means what was built last.
	if _, err := images.Add(writeImageArchive(t, filepath.Join(t.TempDir(), "a.tar"), moves, parts, true), moves); err != nil {
		t.Fatal(err)
	}
	if got := means(t, images, moves); got != first {
		t.Errorf("%s means %s, want the image built last, %s", moves, got, first)
	}

	refs, err := images.References()
	if err != nil || len(refs) != 2 {
		t.Fatalf("the references are %+v, %v", refs, err)
	}
	for i, want := range []string{stays, moves} {
		if r := refs[i]; r.Name != want || r.Digest != first || time.Since(r.Time) > time.Hour || time.Since(r.Time) < -time.Hour {
			t.Errorf("reference %d is %+v", i, r)
		}
	}
	for _, ref := range []string{moves, stays} {
		path, err := images.Archive(ref)
		if err != nil {
			t.Fatal(err)
		}
		archived, err := readArchiveIndex(path)
		if err != nil || archived.Manifests[0].Annotations[AnnotationImageName] != ref {
			t.Errorf("the archive of %s is %+v, %v", ref, archived, err)
		}
	}
}

// TestANameIsInTheRecordAndNotInTheKey: a key is a digest (D-LAW-7), and the record says of which name. The image
// has neither the name nor the time, so it is the same one after a refresh (D-STORE-6).
func TestANameIsInTheRecordAndNotInTheKey(t *testing.T) {
	images := imageStore(t)
	const ref = "example.invalid/some/image:tag"
	addImage(t, images, ref, "layer")
	digest := means(t, images, ref)
	// Written out, so another way to make the key is seen: it would lose every stored reference.
	const key = "image/c03a2f55838fdb22cc42c4f700583cb2684a89ff833b4f20b56fe15d26789d6e"
	entry, ok, err := images.store.LookupEntry(key)
	if err != nil || !ok {
		t.Fatalf("the entry of the reference is %+v, %t, %v", entry, ok, err)
	}
	if entry.Annotations[AnnotationImageName] != ref || entry.Annotations[AnnotationCreated] == "" {
		t.Errorf("the record is %v", entry.Annotations)
	}
	entries, err := images.store.Entries()
	if err != nil || len(entries) != 2 {
		t.Fatalf("%+v, %v", entries, err)
	}
	for _, e := range entries {
		if strings.Contains(e.Key, "some/image") {
			t.Errorf("the key %q has the name", e.Key)
		}
	}
	image, err := images.store.ReadBlob(digest)
	if err != nil || strings.Contains(string(image), ref) || strings.Contains(string(image), entry.Annotations[AnnotationCreated]) {
		t.Errorf("the image is %s, %v", image, err)
	}
	if KeyOf("a", "b") == KeyOf("b", "b") || KeyOf("a", "b") == KeyOf("a", "c") || KeyOf("a", "b", "c") == KeyOf("a", "b c") || KeyOf("a", "b", "c") == KeyOf("a", `b" "c`) {
		t.Error("two entries have one key")
	}
}

func keysOf(idx *readIndexFile) []string {
	out := make([]string, 0, len(idx.Manifests))
	for _, d := range idx.Manifests {
		out = append(out, d.key())
	}
	return out
}

// TestAReferenceToADeletedImageMeansNothing, and Delete leaves no reference behind.
func TestAReferenceToADeletedImageMeansNothing(t *testing.T) {
	images := imageStore(t)
	for ref, layer := range map[string]string{"o/a:1": "a", "o/b:1": "b", "o/c:1": "c"} {
		addImage(t, images, ref, layer)
	}
	if removed, err := images.store.DeleteEntry(means(t, images, "o/a:1")); err != nil || !removed {
		t.Fatal(removed, err)
	}
	if removed, err := images.Delete(means(t, images, "o/b:1")); err != nil || !removed {
		t.Fatal(removed, err)
	}
	for _, ref := range []string{"o/a:1", "o/b:1"} {
		if held, err := images.Has(ref); err != nil || held {
			t.Errorf("%s: %t, %v, want an image that is gone", ref, held, err)
		}
		if path, err := images.Archive(ref); err == nil {
			t.Errorf("%s: an archive of a deleted image at %s", ref, path)
		}
	}
	if got := names(t, images); !slices.Equal(got, []string{"o/c:1"}) {
		t.Errorf("the references are %v", got)
	}
	idx, err := images.store.readIndex()
	if err != nil || slices.Contains(keysOf(idx), referenceKey("o/b:1")) {
		t.Errorf("the index still has the reference: %v, %v", keysOf(idx), err)
	}
	if removed, err := images.Delete("sha256:none"); err != nil || removed {
		t.Errorf("an image that is not there: %t, %v", removed, err)
	}
}
