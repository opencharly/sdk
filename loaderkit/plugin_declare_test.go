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

// pluginTrees gives each named repository a working tree whose charly.yml is the given document,
// and returns the CHARLY_REPO_OVERRIDE value that resolves every release of it there (D-REF-9):
// the plugin documents the closure reads, with no fetch.
func pluginTrees(t *testing.T, docs map[string]string) spec.RefsCollectSeams {
	t.Helper()
	pairs := make([]string, 0, len(docs))
	for repo, doc := range docs {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, repo+"="+dir)
	}
	return spec.RefsCollectSeams{OverrideEnvValue: strings.Join(pairs, ",")}
}

// downloadsByRepo indexes the collected downloads by repository and release.
func downloadsByRepo(got []spec.RemoteDownload) map[string]spec.RemoteDownload {
	out := map[string]spec.RemoteDownload{}
	for _, dl := range got {
		out[dl.RepoPath+":"+dl.Version] = dl
	}
	return out
}

// TestDeclaredPluginsAreCollectedWithoutComposing — the `plugin:` entries of a project and of its
// imports are fetched, each download carrying its declared digest (D-PLUG-4, D-REF-3), and the
// plugin candy is named for its repository whatever key binds it (D-PLUG-1).
func TestDeclaredPluginsAreCollectedWithoutComposing(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	cfg := &spec.Config{
		Plugin:     map[string]spec.PluginRef{"x": declaration("v2026.001.0000", digest)},
		Namespaces: map[string]*spec.Config{"ns": {Plugin: map[string]spec.PluginRef{"x": declaration("v2026.002.0000", digest)}}},
	}
	got, err := CollectRemoteRefs(cfg, nil, pluginTrees(t, map[string]string{"opencharly/plugin-x": "repo: opencharly/plugin-x\n"}))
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
		Plugin:     map[string]spec.PluginRef{"x": declaration("v2026.001.0000", "sha256:"+strings.Repeat("a", 64))},
		Namespaces: map[string]*spec.Config{"ns": {Plugin: map[string]spec.PluginRef{"x": declaration("v2026.001.0000", "sha256:"+strings.Repeat("b", 64))}}},
	}
	_, err := CollectRemoteRefs(cfg, nil, pluginTrees(t, map[string]string{"opencharly/plugin-x": "repo: opencharly/plugin-x\n"}))
	if err == nil || !strings.Contains(err.Error(), "declared with two digests") {
		t.Fatalf("err = %v", err)
	}
}

// TestATrustedTagNeverWeakensAPinnedDigest — a release declared once with a digest and once
// without is one release held to the digest (D-REF-3): no conflict, and the download keeps it.
func TestATrustedTagNeverWeakensAPinnedDigest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	cfg := &spec.Config{
		Plugin:     map[string]spec.PluginRef{"x": declaration("v2026.001.0000", "")},
		Namespaces: map[string]*spec.Config{"ns": {Plugin: map[string]spec.PluginRef{"x": declaration("v2026.001.0000", digest)}}},
	}
	got, err := CollectRemoteRefs(cfg, nil, pluginTrees(t, map[string]string{"opencharly/plugin-x": "repo: opencharly/plugin-x\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Digest != digest {
		t.Fatalf("downloads = %+v", got)
	}
}

// TestADeclaredPluginBringsItsOwnPlugins — the plugin closure (D-PLUG-4, D-PLUG-8): a project that
// declares only vm collects every plugin vm's own document declares, at the releases it pins,
// recursively, cycles included, each in the scope of the plugin that declared it.
func TestADeclaredPluginBringsItsOwnPlugins(t *testing.T) {
	ref := func(word, release string) string {
		return "{repo: opencharly/plugin-" + word + ", release: " + release + "}"
	}
	seams := pluginTrees(t, map[string]string{
		"opencharly/plugin-vm":    "plugin:\n  candy: " + ref("candy", "v2026.276.1100") + "\n  check: " + ref("check", "v2026.276.1100") + "\n",
		"opencharly/plugin-candy": "plugin:\n  os: " + ref("os", "v2026.276.1100") + "\n",
		"opencharly/plugin-check": "plugin:\n  vm: " + ref("vm", "v2026.276.1100") + "\n",
		"opencharly/plugin-os":    "repo: opencharly/plugin-os\n",
	})
	cfg := &spec.Config{Plugin: map[string]spec.PluginRef{"vm": {Repo: "opencharly/plugin-vm", Release: "v2026.276.1100"}}}
	got, err := CollectRemoteRefs(cfg, nil, seams)
	if err != nil {
		t.Fatal(err)
	}
	by := downloadsByRepo(got)
	for _, word := range []string{"vm", "candy", "check", "os"} {
		dl, ok := by["github.com/opencharly/plugin-"+word+":v2026.276.1100"]
		if !ok || len(dl.Refs) != 1 || dl.Refs[0] != "github.com/opencharly/plugin-"+word+"/candy/plugin-"+word {
			t.Errorf("plugin %s was not collected as its own candy: %+v", word, dl)
		}
	}
	if len(got) != 4 {
		t.Fatalf("downloads = %+v", got)
	}
}

// TestAPluginWithoutItsDocumentFailsTheLoad — a declared plugin whose release cannot be read fails,
// naming the declaration, rather than leaving its closure out.
func TestAPluginWithoutItsDocumentFailsTheLoad(t *testing.T) {
	seams := spec.RefsCollectSeams{OverrideEnvValue: "opencharly/plugin-x=" + t.TempDir()}
	cfg := &spec.Config{Plugin: map[string]spec.PluginRef{"x": declaration("v2026.001.0000", "")}}
	_, err := CollectRemoteRefs(cfg, nil, seams)
	if err == nil || !strings.Contains(err.Error(), "plugin x:") || !strings.Contains(err.Error(), "reading its document") {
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
	root := &spec.Config{Plugin: map[string]spec.PluginRef{"x": declaration("v2026.001.0000", digest)}}
	other := &spec.Config{Plugin: map[string]spec.PluginRef{"x": declaration("v2026.002.0000", digest)}}
	root.Namespaces = map[string]*spec.Config{"other": other}
	other.Namespaces = map[string]*spec.Config{"root": root}
	got, err := CollectRemoteRefs(root, nil, pluginTrees(t, map[string]string{"opencharly/plugin-x": "repo: opencharly/plugin-x\n"}))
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

// recordingDownloader serves every download from one tree and records the repositories asked for.
type recordingDownloader struct {
	dir   string
	asked *[]string
}

func (d recordingDownloader) Download(repoPath, _ string) (string, error) {
	*d.asked = append(*d.asked, repoPath)
	return d.dir, nil
}

// TestThePluginDocumentIsFetchedByTheHostQualifiedRepository — a `plugin:` entry writes a GitHub
// repository as `owner/name` (D-REF-3); its own document is fetched by the host-qualified path,
// the one a download turns into a URL.
func TestThePluginDocumentIsFetchedByTheHostQualifiedRepository(t *testing.T) {
	t.Setenv("CHARLY_REPO_CACHE", t.TempDir())
	tree := t.TempDir()
	if err := os.WriteFile(filepath.Join(tree, "charly.yml"), []byte("repo: opencharly/plugin-x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var asked []string
	seams := spec.RefsCollectSeams{
		Downloader:   recordingDownloader{dir: tree, asked: &asked},
		MigrateCache: func(string) error { return nil },
	}
	cfg := &spec.Config{Plugin: map[string]spec.PluginRef{"x": declaration("v2026.001.0000", "")}}
	if _, err := CollectRemoteRefs(cfg, nil, seams); err != nil {
		t.Fatal(err)
	}
	if len(asked) == 0 {
		t.Fatal("the plugin's document was never fetched")
	}
	for _, repo := range asked {
		if repo != "github.com/opencharly/plugin-x" {
			t.Errorf("fetched %q; want github.com/opencharly/plugin-x", repo)
		}
	}
}
