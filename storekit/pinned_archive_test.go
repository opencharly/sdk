package storekit

import (
	"testing"
)

func TestImageStoreArchiveByDigestKeepsPinnedArtifactAfterRebuild(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	images, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	const ref = "example.invalid/fixture:latest"
	before := addImage(t, images, ref, "pinned fixture")
	pinned, ok, err := images.Lookup(ref)
	if err != nil || !ok {
		t.Fatalf("initial Lookup = %v, %v, %v", pinned, ok, err)
	}
	after := addImage(t, images, ref, "different image with the same tag")
	latest, ok, err := images.Lookup(ref)
	if err != nil || !ok || latest == pinned {
		t.Fatalf("rebuild Lookup = %v, %v, %v", latest, ok, err)
	}
	for _, item := range []struct {
		name, want string
		emit       func() (string, error)
	}{
		{"by digest", before.digest, func() (string, error) { return images.ArchiveByDigest(pinned, ref) }},
		{"by tag", after.digest, func() (string, error) { return images.Archive(ref) }},
	} {
		out, err := item.emit()
		if err != nil {
			t.Fatal(err)
		}
		index, err := readArchiveIndex(out)
		if err != nil {
			t.Fatal(err)
		}
		if len(index.Manifests) != 1 || index.Manifests[0].Digest != item.want {
			t.Fatalf("%s got %v, want %s", item.name, index.Manifests, item.want)
		}
	}
	missing, err := DigestOf([]byte("not stored"))
	if err != nil {
		t.Fatal(err)
	}
	if path, err := images.ArchiveByDigest(missing, ref); err == nil || path != "" {
		t.Fatalf("unknown digest = %q,%v", path, err)
	}
	layer, err := DigestOf(before.layer)
	if err != nil {
		t.Fatal(err)
	}
	path, err := images.store.blobPath(layer)
	if err != nil {
		t.Fatal(err)
	}
	changed := append([]byte(nil), before.layer...)
	changed[0] ^= 1
	damage(t, path, changed)
	if path, err := images.ArchiveByDigest(pinned, ref); err == nil || path != "" {
		t.Fatalf("corrupted pinned image = %q,%v", path, err)
	}
}
