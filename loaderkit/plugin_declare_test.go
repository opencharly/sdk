package loaderkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

func declaration(tagOrRev string) spec.RepositoryRef {
	return spec.RepositoryRef("@github.com/opencharly/plugin-x:" + tagOrRev)
}

// pluginTrees gives each named repository a working tree whose charly.yml is the given document,
// and returns the CHARLY_REPO_OVERRIDE value that resolves every tag and rev of it there (D-REF-9):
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

// downloadsByRepo indexes the collected downloads by repository and tag or rev.
func downloadsByRepo(got []spec.RemoteDownload) map[string]spec.RemoteDownload {
	out := map[string]spec.RemoteDownload{}
	for _, dl := range got {
		out[dl.RepoPath+":"+dl.Version] = dl
	}
	return out
}

// TestDeclaredPluginsAreCollectedWithoutComposing — the `plugin:` entries of a project and of its
// imports are fetched at the tag each one writes (D-PLUG-4, D-REF-3), and the
// plugin candy is named for its repository whatever key binds it (D-PLUG-1).
func TestDeclaredPluginsAreCollectedWithoutComposing(t *testing.T) {
	cfg := &spec.Config{
		Plugin:     map[string]spec.RepositoryRef{"x": declaration("v2026.001.0000")},
		Namespaces: map[string]*spec.Config{"ns": {Plugin: map[string]spec.RepositoryRef{"x": declaration("v2026.002.0000")}}},
	}
	got, err := CollectRemoteRefs(cfg, nil, pluginTrees(t, map[string]string{"opencharly/plugin-x": "repo: opencharly/plugin-x\n"}))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, dl := range got {
		if len(dl.Refs) != 1 || dl.Refs[0] != "github.com/opencharly/plugin-x/candy/plugin-x" {
			t.Fatalf("download = %+v", dl)
		}
		seen[dl.Version] = dl.RepoPath
	}
	if len(seen) != 2 || seen["v2026.001.0000"] != "github.com/opencharly/plugin-x" || seen["v2026.002.0000"] == "" {
		t.Fatalf("downloads = %+v", got)
	}
}

// TestADeclaredPluginBringsItsOwnPlugins — the plugin closure (D-PLUG-4, D-PLUG-8): a project that
// declares only vm collects every plugin vm's own document declares, at the tags it writes,
// recursively, cycles included, each in the scope of the plugin that declared it.
func TestADeclaredPluginBringsItsOwnPlugins(t *testing.T) {
	ref := func(word, tag string) string {
		return "'@github.com/opencharly/plugin-" + word + ":" + tag + "'"
	}
	seams := pluginTrees(t, map[string]string{
		"opencharly/plugin-vm":    "plugin:\n  candy: " + ref("candy", "v2026.276.1100") + "\n  check: " + ref("check", "v2026.276.1100") + "\n",
		"opencharly/plugin-candy": "plugin:\n  os: " + ref("os", "v2026.276.1100") + "\n",
		"opencharly/plugin-check": "plugin:\n  vm: " + ref("vm", "v2026.276.1100") + "\n",
		"opencharly/plugin-os":    "repo: opencharly/plugin-os\n",
	})
	cfg := &spec.Config{Plugin: map[string]spec.RepositoryRef{"vm": "@github.com/opencharly/plugin-vm:v2026.276.1100"}}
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

// TestAPluginWithoutItsDocumentFailsTheLoad — a declared plugin whose tree cannot be read fails,
// naming the declaration, rather than leaving its closure out.
func TestAPluginWithoutItsDocumentFailsTheLoad(t *testing.T) {
	seams := spec.RefsCollectSeams{OverrideEnvValue: "opencharly/plugin-x=" + t.TempDir()}
	cfg := &spec.Config{Plugin: map[string]spec.RepositoryRef{"x": declaration("v2026.001.0000")}}
	_, err := CollectRemoteRefs(cfg, nil, seams)
	if err == nil || !strings.Contains(err.Error(), "plugin x:") || !strings.Contains(err.Error(), "reading its document") {
		t.Fatalf("err = %v", err)
	}
}

// TestDeclaredPluginsOnACyclicImportAreCollectedOnce — namespaces that import each other end the
// walk, and each declaration is collected.
func TestDeclaredPluginsOnACyclicImportAreCollectedOnce(t *testing.T) {
	root := &spec.Config{Plugin: map[string]spec.RepositoryRef{"x": declaration("v2026.001.0000")}}
	other := &spec.Config{Plugin: map[string]spec.RepositoryRef{"x": declaration("v2026.002.0000")}}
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

// TestThePluginDocumentIsFetchedByTheHostQualifiedRepository — a plugin's own document is fetched
// by the path its reference writes, host included (D-REF-3), the one a download turns into a URL.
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
	cfg := &spec.Config{Plugin: map[string]spec.RepositoryRef{"x": declaration("v2026.001.0000")}}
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

// TestAPluginIsCollectedAtAnyTagOrRev — a `plugin:` entry names a git tag, a branch, `latest` or a
// commit, on any host (D-REF-3, D-REF-11), and two of them of one plugin are two downloads (D-PLUG-8).
func TestAPluginIsCollectedAtAnyTagOrRev(t *testing.T) {
	const rev = "3f1c0a9d2b4e6f8091a2b3c4d5e6f708192a3b4c"
	refs := []string{"v2026.276.1100", "main", "latest", "feat/x", rev}
	for _, host := range []string{"github.com", "gitlab.com"} {
		root := &spec.Config{Namespaces: map[string]*spec.Config{}}
		for _, v := range refs {
			root.Namespaces["ns-"+v] = &spec.Config{Plugin: map[string]spec.RepositoryRef{
				"x": spec.RepositoryRef("@" + host + "/opencharly/plugin-x:" + v)}}
		}
		repo := host + "/opencharly/plugin-x"
		got, err := CollectRemoteRefs(root, nil, pluginTrees(t, map[string]string{repo: "description: x\n"}))
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		by := downloadsByRepo(got)
		for _, v := range refs {
			if _, ok := by[repo+":"+v]; !ok {
				t.Errorf("%s at %s was not collected: %+v", repo, v, got)
			}
		}
		if len(got) != len(refs) {
			t.Errorf("%s: %d downloads, want %d", host, len(got), len(refs))
		}
	}
}
