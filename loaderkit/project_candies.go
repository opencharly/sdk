package loaderkit

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// project_candies.go — the project's OWN candy set, scanned out of an already-loaded
// *spec.UnifiedFile (K-wave 2 cone R1, A2 unit 3). Relocated verbatim from
// charly/unified.go's projectCandiesScanned.
//
// It moved for the same reason ParseCandyManifest did, one level up: it is the body of the local
// candy scan, and while it lived in core, a plugin holding a perfectly good *spec.UnifiedFile still
// had to round-trip to the host to turn that uf into a ScannedCandy map — the `buildengine-scan-local`
// and `buildengine-namespaced` seams do not exist. Its three dependencies were
// ScanCandyManifest, ScanInlineCandy, and the
// candy-manifest parse — the first two already live in this package, and the third landed here in
// unit 2, so nothing was left that a plugin could not do itself.

// ProjectCandiesScanned scans or synthesizes a candy per uf.Candy entry, returning the
// pre-completion, pre-finalize spec.ScannedCandy values. A `from:` entry is a DIRECTORY-based candy
// scanned off disk through parseDoc; every other entry is INLINE and synthesized from the already-
// decoded body.
//
// rootDir anchors a relative `from:` path and decides the outside-the-project Remote marking below.
// parseDoc is the per-document manifest parse (ParseCandyManifest bound to the caller's Threaded
// snapshot + build vocabulary).
//
// The namespace fold below walks a BY-DESIGN cyclic graph, so it descends through the ONE
// path-scoped guard (namespace_walk.go). Before opencharly/sdk#352 it recursed unguarded and a
// namespace that reaches itself up the current path — the intentional `main<->sub` mutual import,
// or the pre-opencharly/spec#202 self-mount of a same-repo subdirectory import — died with
// `fatal error: stack overflow` (measured: a project carrying a resolved pod target, whose leg
// runs this scan).
func ProjectCandiesScanned(uf *spec.UnifiedFile, rootDir string, parseDoc func(path string) (*spec.CandyYAML, []spec.WordUse, error)) (map[string]spec.ScannedCandy, error) {
	named := map[string]spec.ScannedCandy{}
	out, err := projectCandiesScanned(uf, rootDir, rootDir, parseDoc, NamespaceAncestors{}, named)
	if err != nil {
		return nil, err
	}
	addReferencedNames(out, named, uf)
	return out, nil
}

// projectCandiesScanned carries TWO roots, and they answer different questions:
//
//   - rootDir anchors this UnifiedFile's relative `from:` paths — the namespace's own root
//     when recursing into an imported namespace;
//   - projectRoot is the TOP-LEVEL project's directory, unchanged across the recursion, and
//     is what the outside-the-project Remote marking compares against.
//
// They used to be ONE parameter, which made a candy scanned out of an imported namespace look
// project-local: its directory is inside that namespace's checkout, so a comparison against
// the namespace root never escaped it. The build context is the PROJECT, though, so the
// emitted COPY source became candy/<name>/ — a directory the importing project does not have
// (opencharly/.github#263). Comparing against projectRoot marks the candy Remote, which is
// what makes the build stage it under .build/_candy/ like an @github ref.
func projectCandiesScanned(uf *spec.UnifiedFile, rootDir, projectRoot string, parseDoc func(path string) (*spec.CandyYAML, []spec.WordUse, error), ancestors NamespaceAncestors, named map[string]spec.ScannedCandy) (map[string]spec.ScannedCandy, error) {
	out := map[string]spec.ScannedCandy{}
	leave, ok := ancestors.Enter(uf)
	if !ok {
		return out, nil
	}
	defer leave()
	for name, raw := range uf.Candy {
		il, ok := spec.DecodeInlineCandy(raw)
		if !ok {
			continue
		}
		if il.From != "" {
			// Directory-based candy — reuse the manifest scanner.
			p := il.From
			if !filepath.IsAbs(p) {
				p = filepath.Join(rootDir, p)
			}
			manifest := il.Manifest
			if manifest == "" {
				manifest = spec.UnifiedFileName
			}
			sc, err := scanCandyDir(p, name, manifest, parseDoc)
			if err != nil {
				return nil, fmt.Errorf("candy %q from %q: %w", name, il.From, err)
			}
			// Candies discovered via `include:` of a remote charly.yml live OUTSIDE the workspace's
			// project tree (typically in the github cache under ~/.cache/charly/repos/). Mark them
			// as Remote so the build's host-fs prep (candy/plugin-build's createRemoteCandyCopies)
			// stages them into .build/_candy/ and the emitted Containerfile COPY paths resolve
			// correctly. THIRD instance of the construct-then-mutate-Remote pattern (W9 mutation-site
			// inventory) — distinct from ScanRemoteCandy's explicit-fetch case and
			// QualifyRemoteSiblingDeps's sibling-dep qualification: this one fires on a plain
			// `from:`-directory candy whose resolved path happens to fall outside the project root.
			// Compare against projectRoot — the TOP-LEVEL project, never this namespace's own root,
			// or an imported-namespace candy looks local to the project (opencharly/.github#263).
			// The outside test is exact (`..` or a `../` prefix): the loose `..` string prefix would
			// also mark a project-local directory named `..<x>` Remote.
			if absRoot, err := filepath.Abs(projectRoot); err == nil {
				if absCandy, err := filepath.Abs(p); err == nil {
					if rel, err := filepath.Rel(absRoot, absCandy); err == nil &&
						(rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
						sc.View.Remote = true
					}
				}
			}
			out[name] = sc
			continue
		}
		// Inline candy — synthesize. Always LOCAL (declared directly in this charly.yml), so no
		// remote-sibling qualification is needed — mirrors the W9 spike's local-candy case.
		m, v, refs, err := ScanInlineCandy(name, rootDir, &il.CandyYAML)
		if err != nil {
			return nil, err
		}
		out[name] = spec.ScannedCandy{Model: m, View: v, Refs: refs}
	}
	for name, raw := range uf.Box {
		img, ok := spec.DecodeBox(raw)
		if !ok {
			continue
		}
		own, body, ok := buildkit.OwnCandy(name, img)
		if !ok {
			continue
		}
		m, v, refs, err := ScanInlineCandy(own, rootDir, body)
		if err != nil {
			return nil, fmt.Errorf("the content of box %q: %w", name, err)
		}
		out[own] = spec.ScannedCandy{Model: m, View: v, Refs: refs}
	}
	// Fold the mounted namespaces' candies into the scan (root-wins): a namespace image
	// (pulled via resolveNamespacedBases) composes its candies by BARE name, and those
	// candies live in the namespace's own UnifiedFile — without folding them here, the
	// global candy order fails with "unknown candy" for every namespace image that
	// composes a vendored candy (e.g. distro-cachyos's cachyos base composing
	// cachyos-base-check from its candy/ discover). The recursion mirrors the walk's
	// nested-namespace handling; each namespace's RootDir anchors its own relative
	// `from:` paths, while projectRoot stays the TOP-LEVEL project's root so the Remote
	// marking above still answers the project's question, not the namespace's.
	for alias, ns := range uf.Namespaces {
		if ns == nil {
			continue
		}
		nsNamed := map[string]spec.ScannedCandy{}
		nsCandies, err := projectCandiesScanned(ns, ns.RootDir, projectRoot, parseDoc, ancestors, nsNamed)
		if err != nil {
			return nil, fmt.Errorf("namespace %q candies: %w", alias, err)
		}
		for name, c := range nsCandies {
			if _, exists := out[name]; !exists {
				out[name] = c
			}
			named[alias+"."+name] = namespacedCandy(alias, c, nsCandies)
		}
		for name, c := range nsNamed {
			named[alias+"."+name] = namespacedCandy(alias, c, nsNamed)
		}
	}
	return out, nil
}

// namespacedCandy is the candy c of the namespace alias under its namespaced name (D-REF-1). Its
// requires of candies that namespace holds stay in the namespace (D-REF-6): each takes the same
// prefix, so a root candy of the same bare name cannot replace a sibling.
func namespacedCandy(alias string, c spec.ScannedCandy, nsCandies map[string]spec.ScannedCandy) spec.ScannedCandy {
	c.Refs.Require = append([]spec.CandyRefEntry(nil), c.Refs.Require...)
	for i, r := range c.Refs.Require {
		if _, sibling := nsCandies[r.Bare()]; sibling {
			c.Refs.Require[i].Resolved = alias + "." + r.Bare()
		}
	}
	return c
}

// addReferencedNames adds to out each namespaced candy something in the load names, with what it
// requires. A namespaced name is a second key of an imported candy, so only the named ones join
// the candy set: a set keyed twice would validate and list every imported candy twice.
func addReferencedNames(out, named map[string]spec.ScannedCandy, uf *spec.UnifiedFile) {
	queue := referencedStrings(uf, NamespaceAncestors{})
	for _, c := range out {
		queue = appendRefNames(queue, c.Refs)
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		c, ok := named[name]
		if _, done := out[name]; !ok || done {
			continue
		}
		out[name] = c
		queue = appendRefNames(queue, c.Refs)
	}
}

func appendRefNames(names []string, refs spec.CandyRefs) []string {
	for _, list := range [][]spec.CandyRefEntry{refs.Require, refs.IncludedCandy, refs.BakePlugin} {
		for _, r := range list {
			names = append(names, r.Bare())
		}
	}
	return names
}

// referencedStrings lists every string a box or a deployment of uf and its namespaces writes; a
// namespaced candy name among them is a reference to that candy.
func referencedStrings(uf *spec.UnifiedFile, ancestors NamespaceAncestors) []string {
	leave, ok := ancestors.Enter(uf)
	if !ok {
		return nil
	}
	defer leave()
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			out = append(out, t)
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	for _, doc := range []any{uf.Box, uf.Deploy, uf.PluginKinds} {
		raw, err := json.Marshal(doc)
		if err != nil {
			continue
		}
		var v any
		if json.Unmarshal(raw, &v) == nil {
			walk(v)
		}
	}
	for _, ns := range uf.Namespaces {
		if ns != nil {
			out = append(out, referencedStrings(ns, ancestors)...)
		}
	}
	return out
}
