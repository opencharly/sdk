package loaderkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// A candy fetched by reference resolves its own namespaced names through its repository's
// `import:` (D-REF-6): the importer declares nothing about them.

const (
	nsConsumerRepo = "github.com/opencharly/charly"
	nsVMRepo       = "github.com/opencharly/pod-virtualization"
	nsNodeRef      = nsConsumerRepo + "/packaging"
)

func writeRepoFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(keyless(t, body)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func fetchedNamespaceSeams(dirs map[string]string) ScanSeams {
	parseDoc := func(path string) (*spec.CandyYAML, []spec.WordUse, error) {
		return ParseCandyManifest(path, spec.Threaded{Kinds: map[string]bool{"candy": true}}, spec.CandyVocab{})
	}
	return ScanSeams{
		CollectRemoteRefs: func(map[string]spec.ScannedCandy) ([]spec.RemoteDownload, error) {
			return []spec.RemoteDownload{{RepoPath: nsConsumerRepo, Version: "v2026.001.0001", Refs: []string{nsNodeRef}}}, nil
		},
		EnsureRepo: func(repoPath, _ string) (string, error) { return dirs[repoPath], nil },
		ScanRemote: func(cacheDir, repoPath string, wantRefs map[string]bool) (map[string]spec.ScannedCandy, error) {
			return ScanRemoteCandy(cacheDir, repoPath, wantRefs, parseDoc)
		},
	}
}

func vmRepo(t *testing.T) string {
	return writeRepoFiles(t, map[string]string{
		"charly.yml":                      "discover:\n    - path: candy\n",
		"candy/libvirt-group/charly.yml":  "libvirt-group:\n    candy:\n        description: group\n",
		"candy/virtualization/charly.yml": "virtualization:\n    candy:\n        description: stack\n        require:\n            - libvirt-group\n",
	})
}

func TestScanCandyFromLocal_FetchedCandyResolvesItsImports(t *testing.T) {
	node := "charly:\n    candy:\n        description: node\n        require:\n            - vm.virtualization\n"
	imports := "import:\n    - vm: '@" + nsVMRepo + ":v2026.001.0002'\n"
	for name, files := range map[string]map[string]string{
		"the candy's own document imports":  {"packaging/charly.yml": imports + node},
		"the repository's document imports": {"charly.yml": imports, "packaging/charly.yml": node},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ScanCandyFromLocal(map[string]spec.ScannedCandy{}, nil, fetchedNamespaceSeams(map[string]string{
				nsConsumerRepo: writeRepoFiles(t, files), nsVMRepo: vmRepo(t),
			}))
			if err != nil {
				t.Fatalf("ScanCandyFromLocal: %v", err)
			}
			for _, ref := range []string{nsVMRepo + "/candy/virtualization", nsVMRepo + "/candy/libvirt-group"} {
				if got[ref] == nil {
					t.Errorf("%s was not fetched", ref)
				}
			}
			included := got[nsNodeRef].GetIncludedCandy()
			if len(included) != 1 || included[0].Bare() != nsVMRepo+"/candy/virtualization" {
				t.Errorf("the node composes %v; want the imported candy", included)
			}
		})
	}
}

func TestScanCandyFromLocal_FetchedCandyNamesAMissingImportedCandy(t *testing.T) {
	node := "import:\n    - vm: '@" + nsVMRepo + ":v2026.001.0002'\ncharly:\n    candy:\n        description: node\n        require:\n            - vm.absent\n"
	_, err := ScanCandyFromLocal(map[string]spec.ScannedCandy{}, nil, fetchedNamespaceSeams(map[string]string{
		nsConsumerRepo: writeRepoFiles(t, map[string]string{"packaging/charly.yml": node}), nsVMRepo: vmRepo(t),
	}))
	if err == nil || !strings.Contains(err.Error(), "vm.absent") || !strings.Contains(err.Error(), nsVMRepo) {
		t.Fatalf("err = %v; want it to name the missing candy and the imported repository", err)
	}
}
