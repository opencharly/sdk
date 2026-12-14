package loaderkit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// A candy fetched by reference resolves its own names through its own repository's `import:`, which
// the importer does not see (D-REF-6). A `<namespace>.<name>` it writes names a candy of the
// repository that namespace is bound to (D-REF-1); here it becomes that candy's repository reference,
// so the scan fix-point fetches it like any other.

// resolveFetchedNames rewrites every namespaced name in sc, a candy of repoPath at version whose
// tree is at cacheDir. The namespaces are those of the candy's own document and of its repository's
// root document; the candy's own document wins.
func resolveFetchedNames(sc *spec.ScannedCandy, repoPath, version, cacheDir string, seams ScanSeams) error {
	namespaces, err := documentNamespaces(filepath.Join(cacheDir, spec.UnifiedFileName), sc.Manifest)
	if err != nil || len(namespaces) == 0 {
		return err
	}
	for _, list := range [][]spec.CandyRefEntry{sc.Refs.Require, sc.Refs.IncludedCandy, sc.Refs.BakePlugin} {
		for i, entry := range list {
			if entry.IsRemote() {
				continue
			}
			alias, name, dotted := strings.Cut(entry.Raw, ".")
			ref, bound := namespaces[alias]
			if !dotted || !bound {
				continue
			}
			resolved, err := importedCandyRef(ref, name, repoPath, version, cacheDir, seams)
			if err != nil {
				return fmt.Errorf("%q in %s of %s:%s: %w", entry.Raw, sc.Manifest, repoPath, version, err)
			}
			list[i] = spec.CandyRefEntry{Raw: resolved}
		}
	}
	return nil
}

// documentNamespaces reads the namespaced `import:` entries of each manifest, a later one winning.
// A manifest that does not exist contributes nothing: a repository need not have a root document.
func documentNamespaces(manifests ...string) (map[string]string, error) {
	out := map[string]string{}
	for _, manifest := range manifests {
		data, err := os.ReadFile(manifest)
		if errors.Is(err, os.ErrNotExist) || manifest == "" {
			continue
		}
		if err != nil {
			return nil, err
		}
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		for {
			var doc struct {
				Import spec.ImportList `yaml:"import"`
			}
			if err := decoder.Decode(&doc); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, fmt.Errorf("%s: import: %w", manifest, err)
			}
			for _, entry := range doc.Import {
				if entry.Namespace != "" {
					out[entry.Namespace] = entry.Ref
				}
			}
		}
	}
	return out, nil
}

// importedCandyRef is the repository reference of the candy `name` in the project `importRef` binds,
// seen from a repository at cacheDir: another repository at its release, or a directory of the same
// one. A dotted rest walks that project's own namespaces.
func importedCandyRef(importRef, name, repoPath, version, cacheDir string, seams ScanSeams) (string, error) {
	var repo, release, dir string
	if spec.IsRemoteCandyRefString(importRef) {
		parsed := spec.ParseRemoteRef(importRef)
		repo, release = parsed.RepoPath, parsed.Version
		tree, err := seams.EnsureRepo(repo, release)
		if err != nil {
			return "", fmt.Errorf("downloading %s:%s: %w", repo, release, err)
		}
		dir = tree
	} else {
		release = version
		repo = repoPath + "/" + filepath.ToSlash(filepath.Clean(importRef))
		dir = filepath.Join(cacheDir, importRef)
	}
	if alias, rest, dotted := strings.Cut(name, "."); dotted {
		namespaces, err := documentNamespaces(filepath.Join(dir, spec.UnifiedFileName))
		if err != nil {
			return "", err
		}
		if ref, bound := namespaces[alias]; bound {
			return importedCandyRef(ref, rest, repo, release, dir, seams)
		}
	}
	candies, err := seams.ScanRemote(dir, repo, map[string]bool{repo: true})
	if err != nil {
		return "", fmt.Errorf("scanning %s:%s: %w", repo, release, err)
	}
	for ref, candy := range candies {
		if candy.Model.Name == name {
			return "@" + ref + ":" + release, nil
		}
	}
	return "", fmt.Errorf("%s:%s has no candy %q", repo, release, name)
}
