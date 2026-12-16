package packagekit

// plugin_depends.go — the OS packages a variant's plugins declare, unioned into the
// package's Depends (DESIGN D-CANDY-6: "a plugin's packages enter those packages
// through the union of the plugins a variant lists, never as a transcribed list").
//
// Each listed plugin's candy ships beside its binary as <plugin>.candy.yml (the
// charly release copies the candy the binary was built from). The candy is read
// with the loader's own canonicalization and package derivation, and its packages
// are resolved with the SAME cascade an image build uses
// (deploykit.ResolveCascadePackages) — no second implementation of either.

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/sdk/loaderkit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// pluginCandySuffix names a plugin's candy file in the plugins dir.
const pluginCandySuffix = ".candy.yml"

// PluginDepends returns, in first-seen order without duplicates, the OS packages the
// listed plugins declare for one nFPM format, resolved for the OS family osID.
//
// The resolution is the candy package cascade: a candy's image-independent top
// `package:` list, then its `os_override:` section for the package format
// (deb/rpm/pac), then its section for osID. osID may be empty: then only the
// OS-agnostic declarations apply, and a plugin that declares an OS-level section
// FAILS the call by name — its packages would otherwise be dropped silently. Every
// listed plugin's candy is read for every format; a missing candy, or a section that
// carries a raw extra a package Depends cannot express (the `package_repo:` blocks the
// resolver surfaces as `repo`), fails loudly. A manager package (`<manager>:<locator>`)
// is a builder's, not an OS package, so it is excluded from the Depends rather than
// refused. An nFPM format no candy can declare packages for (msix) then contributes
// nothing.
//
// Only the plugin candy's OWN package declarations count: D-CANDY-6 makes a plugin
// candy's `package:`/`os_override:` the statement of "the OS packages the plugin
// needs in order to run". The candies it composes (`require:`, inner candies) are
// image composition, not that statement, so they do not enter the union.
func PluginDepends(pluginsDir string, plugins []string, nfpmFormat, osID string) ([]string, error) {
	tag := deploykit.PackageFormatForNFPM(nfpmFormat)
	var out []string
	for _, p := range plugins {
		file := pluginFileName(p) // the variant names the word; messages name the installed file
		m, v, err := readPluginCandy(pluginsDir, p)
		if err != nil {
			return nil, err
		}
		if tag == "" {
			continue // msix takes no plugin packages, so no OS is needed either
		}
		if osID == "" {
			if osKeys := osLevelSections(m); len(osKeys) > 0 {
				return nil, fmt.Errorf("plugin %s declares OS-level packages for %v; pass the target OS (--os) so they are resolved, not dropped", file, osKeys)
			}
		}
		box := &deploykit.ResolvedBox{}
		if osID != "" {
			box.Distro = []string{osID}
		}
		box.Pkg = tag
		// The third return (matched) only reports whether any distro section applied;
		// a candy with top-level packages alone, or none, is valid. The cascade
		// returns no error.
		pkgs, extras, _ := deploykit.ResolveCascadePackages(deploykit.NewSpecCandyModel(m, v), box)
		if keys := unexpressibleExtras(extras); len(keys) > 0 {
			return nil, fmt.Errorf("plugin %s declares %v for %s/%s, which a package Depends cannot express", file, keys, nfpmFormat, osID)
		}
		out = unionNames(out, pkgs)
	}
	return out, nil
}

// unexpressibleExtras returns the sorted non-package keys the cascade resolved
// (`repo`, from an authored `package_repo:`, and the raw extras a section carries) that
// carry a value. The "package" key is the package list itself.
func unexpressibleExtras(extras map[string]any) []string {
	var keys []string
	for k, v := range extras {
		if k == "package" || v == nil {
			continue
		}
		if rv := reflect.ValueOf(v); (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Map) && rv.Len() == 0 {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// readPluginCandy reads <pluginsDir>/<plugin>.candy.yml — a candy document whose
// top-level key is the plugin's name — through the loader's canonicalization and
// package derivation.
func readPluginCandy(pluginsDir, word string) (spec.CandyModel, spec.CandyView, error) {
	// the variant names the word; the candy file is plugin-<word>'s (D-PLUG-1, D-PLUG-4)
	plugin := pluginFileName(word)
	path := filepath.Join(pluginsDir, plugin+pluginCandySuffix)
	data, err := os.ReadFile(path)
	if err != nil {
		return spec.CandyModel{}, spec.CandyView{}, fmt.Errorf("plugin %s ships no candy (%s): %w", plugin, path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return spec.CandyModel{}, spec.CandyView{}, fmt.Errorf("parse %s: %w", path, err)
	}
	body := candyBody(&doc, plugin)
	if body == nil {
		return spec.CandyModel{}, spec.CandyView{}, fmt.Errorf("%s has no %s.candy node", path, plugin)
	}
	if err := loaderkit.NormalizeEntityNode(body, reflect.TypeFor[spec.CandyYAML]()); err != nil {
		return spec.CandyModel{}, spec.CandyView{}, fmt.Errorf("normalize %s: %w", path, err)
	}
	var ly spec.CandyYAML
	if err := body.Decode(&ly); err != nil {
		return spec.CandyModel{}, spec.CandyView{}, fmt.Errorf("decode %s: %w", path, err)
	}
	// ScanInlineCandy's third return is the candy's composition refs (spec.CandyRefs:
	// require/inner/bake_plugin), not an error; they are deliberately outside the
	// union (see PluginDepends).
	m, v, _ := loaderkit.ScanInlineCandy(plugin, pluginsDir, &ly)
	return m, v, nil
}

// candyBody returns the `<name>: {candy: …}` body node of a candy document, or nil.
func candyBody(doc *yaml.Node, name string) *yaml.Node {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != name || root.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		node := root.Content[i+1]
		for j := 0; j+1 < len(node.Content); j += 2 {
			if node.Content[j].Value == "candy" {
				return node.Content[j+1]
			}
		}
	}
	return nil
}

// osLevelSections returns the sorted `os_override:` keys of a candy that name an OS rather than
// a package format. The image-independent base section is not an OS: it applies to every image,
// so it needs no `--os` (a repository it carries is still refused as unexpressible below).
func osLevelSections(m spec.CandyModel) []string {
	var keys []string
	for k := range m.TagSections {
		if k != deploykit.PackageBaseSection && !deploykit.IsPackageFormat(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}
