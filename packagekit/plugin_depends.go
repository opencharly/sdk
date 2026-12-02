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
	"gopkg.in/yaml.v3"
)

// pluginCandySuffix names a plugin's candy file in the plugins dir.
const pluginCandySuffix = ".candy.yml"

// PluginDepends returns, in first-seen order without duplicates, the OS packages the
// listed plugins declare for one nFPM format, resolved for the OS family osID.
//
// The resolution is the candy package cascade: a candy's top `package:` list, then
// its format-level `distro:` section (deb/rpm/pac/apk), then its section for osID.
// osID may be empty: then only the OS-agnostic declarations apply, and a plugin that
// declares an OS-level section FAILS the call by name — its packages would otherwise
// be dropped silently. An nFPM format no candy can declare packages for (ipk, msix)
// contributes nothing. A listed plugin with no candy file in pluginsDir fails loudly.
func PluginDepends(pluginsDir string, plugins []string, nfpmFormat, osID string) ([]string, error) {
	tag := deploykit.PackageFormatForNFPM(nfpmFormat)
	if tag == "" {
		return nil, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range plugins {
		m, v, err := readPluginCandy(pluginsDir, p)
		if err != nil {
			return nil, err
		}
		if osID == "" {
			if osKeys := osLevelSections(m); len(osKeys) > 0 {
				return nil, fmt.Errorf("plugin %s declares OS-level packages for %v; pass the target OS (--os) so they are resolved, not dropped", p, osKeys)
			}
		}
		box := &deploykit.ResolvedBox{}
		if osID != "" {
			box.Distro = []string{osID}
		}
		box.Pkg = tag
		pkgs, _, _ := deploykit.ResolveCascadePackages(deploykit.NewSpecCandyModel(m, v), box)
		for _, name := range pkgs {
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out, nil
}

// readPluginCandy reads <pluginsDir>/<plugin>.candy.yml — a candy document whose
// top-level key is the plugin's name — through the loader's canonicalization and
// package derivation.
func readPluginCandy(pluginsDir, plugin string) (spec.CandyModel, spec.CandyView, error) {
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

// osLevelSections returns the sorted `distro:` keys of a candy that name an OS
// rather than a package format.
func osLevelSections(m spec.CandyModel) []string {
	var keys []string
	for k := range m.TagSections {
		if !deploykit.IsPackageFormat(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}
