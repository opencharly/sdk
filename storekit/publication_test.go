package storekit

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestImageAddRejectsIncompleteIndex(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	s, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	ref := "example.invalid/test:one"
	good := newImageParts(t, "previous valid layer")
	old, err := s.Add(writeImageArchive(t, filepath.Join(t.TempDir(), "good.tar"), ref, good, true), ref)
	if err != nil || old == "" {
		t.Fatalf("valid control: %q %v", old, err)
	}
	bad := newImageParts(t, "a different layer named by the manifest")
	bad.layer = []byte("a tar member that is not named by the manifest")
	got, err := s.Add(writeImageArchive(t, filepath.Join(t.TempDir(), "bad.tar"), ref, bad, true), ref)
	if got != "" || err == nil {
		if got != "" {
			p, rerr := s.ArchiveByDigest(got, ref)
			t.Logf("Add returned %s but reading returned %q %v", got, p, rerr)
		}
		t.Fatalf("incomplete archive accepted: %q %v", got, err)
	}
	if v, ok, err := s.Lookup(ref); v != old || !ok || err != nil {
		t.Fatalf("prior ref changed: %q %v %v", v, ok, err)
	}
	t.Log("Add rejects missing manifest layer, emits no receipt, and retains previous exact digest")
}

func TestPublishIndexUsesExactGraph(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	s, err := OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	put := func(p []byte) string {
		t.Helper()
		d, err := s.store.PutBlob(p)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	stage := func(label string) (string, string) {
		parts := newImageParts(t, label)
		put(parts.config)
		layer := put(parts.layer)
		manifest := put(parts.manifest)
		idx := storeIndex{SchemaVersion: 2, MediaType: MediaTypeOCIIndex, Manifests: []indexDescriptor{{Digest: manifest, MediaType: mediaTypeOCIManifest, Size: int64(len(parts.manifest))}}}
		data, err := json.Marshal(idx)
		if err != nil {
			t.Fatal(err)
		}
		return put(data), layer
	}
	ctx := context.Background()
	ref := "example.invalid/cache:latest"
	root, layer := stage("a good staged image")
	for _, name := range []string{ref, "example.invalid/cache:alias"} {
		got, err := s.PublishIndex(ctx, root, name)
		if err != nil || got != root {
			t.Fatalf("publish %s=%q %v", name, got, err)
		}
		if got, ok, err := s.Lookup(name); err != nil || !ok || got != root {
			t.Fatalf("lookup %s=%q %v %v", name, got, ok, err)
		}
	}
	if err = s.store.RemoveBlob(layer); err == nil {
		t.Fatal("cleanup removed a referenced layer")
	}
	path, err := s.ArchiveByDigest(root, "x")
	if err != nil || path == "" {
		t.Fatalf("reopen=%q %v", path, err)
	}
	missing, d := stage("cleanup ordered first")
	if err = s.store.RemoveBlob(d); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PublishIndex(ctx, missing, ref); got != "" || err == nil {
		t.Fatalf("incomplete publish=%q %v", got, err)
	}
	candidate, d := stage("cancellation while waiting for publication")
	lock, err := s.store.lockLayout(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	got, pubErr := s.PublishIndex(bounded, candidate, ref)
	cancel()
	if err = lock(); err != nil {
		t.Fatal(err)
	}
	if got != "" || !errors.Is(pubErr, context.DeadlineExceeded) {
		t.Fatalf("canceled publish=%q %v", got, pubErr)
	}
	if err = s.store.RemoveBlob(d); err != nil {
		t.Fatalf("canceled publish kept the staged bytes live: %v", err)
	}
	if got, ok, err := s.Lookup(ref); got != root || !ok || err != nil {
		t.Fatalf("failed publication moved ref: %q %v %v", got, ok, err)
	}
}
