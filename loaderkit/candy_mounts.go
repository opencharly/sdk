package loaderkit

// candy_mounts.go — the CONFIG-path reader of a box's declared candy mount points (D-VOL-1).
//
// The BOX-MODEL path reaches a candy's mount points through spec.CandyReader.Mounts() (the
// ResolvedCandyMount set: Path, Lease, Writable, Pull), because the build scan builds the candy
// views. The deploy CONFIG path holds only a *spec.UnifiedFile, whose uf.Candy entries are directory
// REFERENCES (`{"from":"candy/<name>","__manifest":"charly.yml"}`), not decoded bodies — so a deploy
// plugin's config_setup mount resolver sees zero mount points and can neither take the writer lease
// (D-VOL-6) nor run the pull legs (D-PULL-1).
//
// This helper reads the ONE field the config path needs — the authored `mount:` map — straight from
// each candy in the box chain and maps it to the ResolvedCandyMount set Mounts() produces. It does
// NOT go through the full ParseCandyManifest scan: that scan desugars the candy's `plan:` and needs
// the host's registry-derived Threaded snapshot + build vocabulary, which a plugin does not hold, so
// it fails on an ordinary candy whose plan carries a builtin `command:` step. The authored `mount:`
// map is plain YAML with no such dependence, and #MountPoint's schema default (`lease: *exclusive`),
// which the CUE decode applies on the box-model path, is applied here explicitly so the two agree.

import (
	"fmt"
	"github.com/opencharly/sdk/deploykit"
	"os"
	"path/filepath"
	"sort"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
	"gopkg.in/yaml.v3"
)

// CandyMountsForBox returns the resolved mount points every candy in boxName's chain declares, one
// entry per mount-point name, sorted by name. A name a more-specific box already declared is skipped
// — the precedence CollectBoxVolume uses (outermost wins). Each entry carries Path, the Lease mode
// with the #MountPoint default applied, Writable and Pull — the set spec.CandyReader.Mounts() yields
// on the box-model path.
//
// A candy whose uf.Candy entry is a `from:` directory reference is read from its manifest, so a chain
// candy that declares mounts never silently vanishes: an unreadable manifest is an error. A boxName
// absent from the unified file yields no mounts and no error (the caller passed something that is not
// a project box), so an image-ref argument degrades to "no candy chain" instead of failing a config.
func CandyMountsForBox(uf *spec.UnifiedFile, boxName string) ([]spec.ResolvedCandyMount, error) {
	if uf == nil {
		return nil, fmt.Errorf("candy mounts: the unified file is nil")
	}
	chain := boxCandyChainNames(uf, boxName)

	var out []spec.ResolvedCandyMount
	seen := make(map[string]bool)
	for _, name := range chain {
		raw, ok := uf.Candy[name]
		if !ok {
			continue
		}
		il, ok := spec.DecodeInlineCandy(raw)
		if !ok {
			return nil, fmt.Errorf("candy %q: undecodable inline body", name)
		}
		mounts, err := candyMountMap(uf, name, il)
		if err != nil {
			return nil, err
		}
		keys := make([]string, 0, len(mounts))
		for k := range mounts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if seen[k] {
				continue
			}
			seen[k] = true
			mp := mounts[k]
			lease := mp.Lease
			if lease == "" {
				lease = deploykit.DefaultVolumeLease // #MountPoint.lease's schema default, the one the CUE decode applies
			}
			out = append(out, spec.ResolvedCandyMount{
				Name:     k,
				Path:     string(mp.Path),
				Lease:    lease,
				Writable: mp.Writable,
				Pull:     mp.Pull,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// candyMountMap returns one candy's authored `mount:` map: the inline body's map, or the manifest's
// `candy.mount:` for a `from:` candy. A missing manifest is an error; a manifest that simply declares
// no `mount:` is nil (legitimate — not every candy mounts a volume).
func candyMountMap(uf *spec.UnifiedFile, name string, il *spec.InlineCandy) (map[string]spec.MountPoint, error) {
	if il.From == "" {
		return il.Mount, nil
	}
	dir := il.From
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(uf.RootDir, dir)
	}
	manifest := il.Manifest
	if manifest == "" {
		manifest = spec.UnifiedFileName
	}
	path := filepath.Join(dir, manifest)
	if !kit.FileExists(path) {
		return nil, fmt.Errorf("candy %q: manifest %s not found under %q — a `from:` candy in the box chain must be readable, never silently empty", name, manifest, dir)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("candy %q: read %s: %w", name, path, err)
	}
	// Node-form manifest `<name>: {candy: {..., mount: {...}}}` (or a stacked manifest carrying
	// sibling entities). Decode ONLY the candy node's `mount:` map — the field this helper reads —
	// so no plan desugar or registry is involved. A pointer candy node distinguishes "this entry has
	// a candy body" (so a manifest keyed by another name is still found) from "no mount declared".
	var doc map[string]struct {
		Candy *struct {
			Mount map[string]spec.MountPoint `yaml:"mount"`
		} `yaml:"candy"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("candy %q: parse %s: %w", name, path, err)
	}
	if e, ok := doc[name]; ok {
		if e.Candy == nil {
			return nil, fmt.Errorf("candy %q: %s has no `candy:` body under key %q", name, path, name)
		}
		return e.Candy.Mount, nil
	}
	for _, e := range doc {
		if e.Candy != nil {
			return e.Candy.Mount, nil
		}
	}
	return nil, fmt.Errorf("candy %q: no candy body found in %s", name, path)
}

// boxCandyChainNames walks the box chain (box → base/from → …) and returns every candy name it
// composes, outermost-first, deduplicated. It is the unified-file-only analogue of the cfg+layers
// boxChain walk: the config path has the resolved uf.Box map but no *spec.Config, and reading
// uf.Box through spec.BoxConfigFrom is the SAME typed door every other uf.Box consumer uses.
func boxCandyChainNames(uf *spec.UnifiedFile, boxName string) []string {
	var out []string
	seen := make(map[string]bool)
	visited := make(map[string]bool)
	for name := boxName; name != ""; {
		bc, ok := spec.BoxConfigFrom(uf.Box, name)
		if !ok {
			break
		}
		for _, ref := range bc.Candy {
			c := ref
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
		if visited[name] {
			break // cycle guard: a malformed box chain must terminate
		}
		visited[name] = true
		name = bc.Base
		if name == "" {
			name = bc.From
		}
	}
	return out
}
