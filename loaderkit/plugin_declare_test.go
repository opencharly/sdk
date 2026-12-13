package loaderkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/refs"
	"github.com/opencharly/spec/spec"
)

func declaration(release, digest string) spec.PluginRef {
	return spec.PluginRef{Repo: "opencharly/plugin-x", Release: spec.Release(release), Digest: spec.Digest(digest)}
}

// TestDeclaredPluginsAreCollectedWithoutComposing — the `plugin:` entries of a project and of its
// imports are fetched, each download carrying its declared digest (D-PLUG-4, D-REF-3).
func TestDeclaredPluginsAreCollectedWithoutComposing(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	cfg := &spec.Config{
		Plugin:     map[string]spec.PluginRef{"plugin-x": declaration("v2026.001.0000", digest)},
		Namespaces: map[string]*spec.Config{"ns": {Plugin: map[string]spec.PluginRef{"plugin-x": declaration("v2026.002.0000", digest)}}},
	}
	got, err := CollectRemoteRefs(cfg, nil, spec.RefsCollectSeams{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, dl := range got {
		if dl.Digest != digest || len(dl.Refs) != 1 || dl.Refs[0] != "github.com/opencharly/plugin-x/candy/plugin-x" {
			t.Fatalf("download = %+v", dl)
		}
		seen[dl.Version] = dl.RepoPath
	}
	if len(seen) != 2 || seen["v2026.001.0000"] != "github.com/opencharly/plugin-x" || seen["v2026.002.0000"] == "" {
		t.Fatalf("downloads = %+v", got)
	}
}

func TestOneReleaseDeclaredWithTwoDigestsFails(t *testing.T) {
	cfg := &spec.Config{
		Plugin:     map[string]spec.PluginRef{"plugin-x": declaration("v2026.001.0000", "sha256:"+strings.Repeat("a", 64))},
		Namespaces: map[string]*spec.Config{"ns": {Plugin: map[string]spec.PluginRef{"plugin-x": declaration("v2026.001.0000", "sha256:"+strings.Repeat("b", 64))}}},
	}
	_, err := CollectRemoteRefs(cfg, nil, spec.RefsCollectSeams{})
	if err == nil || !strings.Contains(err.Error(), "declared with two digests") {
		t.Fatalf("err = %v", err)
	}
}

// TestFetchedReleaseIsHeldToItsDeclaredDigest — the pristine export and a view derived from it are
// verified; a tree outside the cache (a local override) is not the release.
func TestFetchedReleaseIsHeldToItsDeclaredDigest(t *testing.T) {
	t.Setenv("CHARLY_REPO_CACHE", t.TempDir())
	dl := spec.RemoteDownload{RepoPath: "github.com/opencharly/plugin-x", Version: "v2026.001.0000"}
	pristine, err := refs.RepoCachePath(dl.RepoPath, dl.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pristine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pristine, "charly.yml"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dl.Digest, err = refs.TreeDigest(pristine); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pristine, pristine + ".view.abc"} {
		if err := verifyFetchedRelease(dl, path); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	if err := os.WriteFile(filepath.Join(pristine, "charly.yml"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pristine, pristine + ".view.abc"} {
		if err := verifyFetchedRelease(dl, path); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
			t.Fatalf("%s: a tampered release passed: %v", path, err)
		}
	}
	if err := verifyFetchedRelease(dl, t.TempDir()); err != nil {
		t.Fatalf("an override tree was held to the digest: %v", err)
	}
}

// TestDeclaredPluginsOnACyclicImportAreCollectedOnce — namespaces that import each other end the
// walk, and each declaration is collected.
func TestDeclaredPluginsOnACyclicImportAreCollectedOnce(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	root := &spec.Config{Plugin: map[string]spec.PluginRef{"plugin-x": declaration("v2026.001.0000", digest)}}
	other := &spec.Config{Plugin: map[string]spec.PluginRef{"plugin-x": declaration("v2026.002.0000", digest)}}
	root.Namespaces = map[string]*spec.Config{"other": other}
	other.Namespaces = map[string]*spec.Config{"root": root}
	got, err := CollectRemoteRefs(root, nil, spec.RefsCollectSeams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("downloads = %+v", got)
	}
}

// TestNoConfigDeclaresNoPlugin — a caller without a project config, and an unresolved namespace,
// collect no declaration.
func TestNoConfigDeclaresNoPlugin(t *testing.T) {
	for _, cfg := range []*spec.Config{nil, {Namespaces: map[string]*spec.Config{"gone": nil}}} {
		got, err := CollectRemoteRefs(cfg, nil, spec.RefsCollectSeams{})
		if err != nil || len(got) != 0 {
			t.Fatalf("got %+v, err %v", got, err)
		}
	}
}
