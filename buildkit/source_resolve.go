package buildkit

import (
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/spec"
)

// source_resolve.go — resolving the source a box starts from and the os it names (DESIGN §14.1,
// §16.3, D-SRC-2). A box's `from:` names a box or a source; walking a box chain ends at a
// source, and the source names its `os` node. The os fixes the package manager (and so the build
// format the image installs), the `os_override:` keys that match (its own name, then its family),
// and the vocabulary its `inherit:` words extend.

const (
	sourceOriginOci       = "oci"
	sourceOriginDisk      = "disk"
	sourceOriginIso       = "iso"
	sourceOriginBootstrap = "bootstrap"
)

// sourceOrigin is a source resolved with its os node: the terminal starting point of a box's
// `from:` chain.
type sourceOrigin struct {
	Name             string
	Origin           string
	Oci              string
	BootstrapBuilder string
	OsName           string
	Os               *spec.Os
	TagChain         []string // os_override: cascade levels, most specific first
	Format           string   // the package format the os's package manager installs
}

// resolveRefContext descends a namespace-qualified ref through cfg.Namespaces and returns the
// config and the leaf name it addresses. ok=false when a namespace segment is missing.
func resolveRefContext(cfg *spec.Config, ref string) (*spec.Config, string, bool) {
	cur := cfg
	for {
		ns, rest, qualified := spec.SplitNamespaceRef(ref)
		if !qualified {
			return cur, ref, true
		}
		sub, found := cur.Namespaces[ns]
		if !found {
			return nil, "", false
		}
		cur = sub
		ref = rest
	}
}

// resolveBoxRef resolves ref to a box of cfg or one of its namespaces, returning the box, the
// config it lives in and its leaf name.
func resolveBoxRef(cfg *spec.Config, ref string) (spec.BoxConfig, *spec.Config, string, bool) {
	sub, leaf, ok := resolveRefContext(cfg, ref)
	if !ok {
		return spec.BoxConfig{}, nil, "", false
	}
	img, ok := sub.BoxConfig(leaf)
	if !ok {
		return spec.BoxConfig{}, nil, "", false
	}
	return img, sub, leaf, true
}

// sourceOriginOf reads one authored #Source body (its generated spec.Source map) into the one
// origin it names, the oci image or bootstrap builder that origin carries, and its os reference.
func sourceOriginOf(ref string, body spec.Source) (origin, oci, bootstrapBuilder, osRef string, err error) {
	osRef, _ = body["os"].(string)
	switch {
	case body["oci"] != nil:
		v, ok := body["oci"].(string)
		if !ok || v == "" {
			return "", "", "", "", fmt.Errorf("source %q: oci origin is not an image reference", ref)
		}
		return sourceOriginOci, v, "", osRef, nil
	case body["bootstrap"] != nil:
		m, ok := body["bootstrap"].(map[string]any)
		if !ok {
			return "", "", "", "", fmt.Errorf("source %q: bootstrap origin is not a mapping", ref)
		}
		b, _ := m["builder"].(string)
		if b == "" {
			return "", "", "", "", fmt.Errorf("source %q: bootstrap origin names no builder", ref)
		}
		return sourceOriginBootstrap, "", b, osRef, nil
	case body["disk"] != nil:
		return sourceOriginDisk, "", "", osRef, nil
	case body["iso"] != nil:
		return sourceOriginIso, "", "", osRef, nil
	}
	return "", "", "", "", fmt.Errorf("source %q: names no origin (oci, disk, iso or bootstrap)", ref)
}

// lookupSource resolves ref to a source node of cfg (or one of its namespaces) together with
// the os node it names. ok=false means ref names no source at all; a source whose os is missing
// or carries no package format is an error (D-SRC-2).
func lookupSource(cfg *spec.Config, ref string) (sourceOrigin, bool, error) {
	scfg, leaf, ok := resolveRefContext(cfg, ref)
	if !ok {
		return sourceOrigin{}, false, nil
	}
	raw, ok := scfg.PluginKinds["source"][leaf]
	if !ok {
		return sourceOrigin{}, false, nil
	}
	var body spec.Source
	if err := json.Unmarshal(raw, &body); err != nil {
		return sourceOrigin{}, true, fmt.Errorf("source %q: %w", ref, err)
	}
	origin, oci, bootstrapBuilder, osRef, err := sourceOriginOf(ref, body)
	if err != nil {
		return sourceOrigin{}, true, err
	}
	if osRef == "" {
		return sourceOrigin{}, true, fmt.Errorf("source %q: names no os node (D-SRC-2)", ref)
	}
	ocfg, oleaf, ok := resolveRefContext(scfg, osRef)
	if !ok {
		return sourceOrigin{}, true, fmt.Errorf("source %q: os %q: namespace not found", ref, osRef)
	}
	oraw, ok := ocfg.PluginKinds["os"][oleaf]
	if !ok {
		return sourceOrigin{}, true, fmt.Errorf("source %q: os %q is not an os node of the project (D-SRC-2)", ref, osRef)
	}
	var os spec.Os
	if err := json.Unmarshal(oraw, &os); err != nil {
		return sourceOrigin{}, true, fmt.Errorf("source %q: os %q: %w", ref, osRef, err)
	}
	chain, err := osTagChain(ocfg, oleaf, &os)
	if err != nil {
		return sourceOrigin{}, true, fmt.Errorf("source %q: %w", ref, err)
	}
	format, err := packageFormat(string(os.Package_manager))
	if err != nil {
		return sourceOrigin{}, true, fmt.Errorf("source %q: os %q: %w", ref, osRef, err)
	}
	return sourceOrigin{
		Name:             ref,
		Origin:           origin,
		Oci:              oci,
		BootstrapBuilder: bootstrapBuilder,
		OsName:           oleaf,
		Os:               &os,
		TagChain:         chain,
		Format:           format,
	}, true, nil
}

// osTagChain returns the os_override: cascade levels for an os node, most specific first: the
// node's own name, then family:version when it declares a version, then its family (DESIGN
// §16.1, D-SRC-2: keys match the os node name or its family). Every os its `inherit:` words name
// contributes its own levels after it, least specific last.
func osTagChain(cfg *spec.Config, name string, os *spec.Os) ([]string, error) {
	type nodeKey struct {
		cfg  *spec.Config
		name string
	}
	visited := map[nodeKey]bool{}
	var out []string
	add := func(t string) {
		if t == "" {
			return
		}
		for _, seen := range out {
			if seen == t {
				return
			}
		}
		out = append(out, t)
	}
	var walk func(cfg *spec.Config, name string, os *spec.Os) error
	walk = func(cfg *spec.Config, name string, os *spec.Os) error {
		k := nodeKey{cfg, name}
		if visited[k] {
			return nil
		}
		visited[k] = true
		if os.Family == "" {
			add(name)
		} else {
			if name != string(os.Family) {
				add(name)
			}
			if os.Version != "" {
				add(string(os.Family) + ":" + string(os.Version))
			}
			add(string(os.Family))
		}
		for _, inh := range os.Inherit {
			// DESIGN §16.4: `inherit` names the os WORDS whose vocabulary this os extends (e.g.
			// fedora-43 inherits `fedora`), not node references — an inherited word need not be
			// an os node. When an os node of that name exists its levels follow; otherwise the
			// word itself is the less-specific cascade level.
			word := string(inh)
			icfg, leaf, ok := resolveRefContext(cfg, word)
			if !ok {
				add(word)
				continue
			}
			raw, exists := icfg.PluginKinds["os"][leaf]
			if !exists {
				add(word)
				continue
			}
			var ios spec.Os
			if err := json.Unmarshal(raw, &ios); err != nil {
				return fmt.Errorf("os %q: inherit %q: %w", name, inh, err)
			}
			if err := walk(icfg, leaf, &ios); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(cfg, name, os); err != nil {
		return nil, err
	}
	return out, nil
}

// packageFormats maps an os's package_manager to the package format its builds install (the
// build vocabulary names the formats rpm, deb and pac).
var packageFormats = map[string]string{
	"apt":    "deb",
	"dnf":    "rpm",
	"zypper": "rpm",
	"pacman": "pac",
}

// packageFormat returns the build format the package manager installs.
func packageFormat(pm string) (string, error) {
	f, ok := packageFormats[pm]
	if !ok {
		return "", fmt.Errorf("package_manager %q has no build format", pm)
	}
	return f, nil
}
