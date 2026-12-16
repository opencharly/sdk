package deploykit

import (
	"slices"

	"github.com/opencharly/spec/spec"
)

// content_resolve.go — the ONE #Content cascade resolver. DESIGN §16.1 gives a candy's
// `os_override:` section the same content fields (#Content) as the candy itself, with the most
// specific key winning. Resolution follows the SAME node→family→base chain as packages
// (CascadeTagChain, ResolveCascadePackages): the candy-level base section
// (PackageBaseSection) is least specific, then every matching tag section is applied least →
// most specific, so an exact os node beats its family and both beat the base.

// ResolvedContent is a candy's #Content resolved for one image: the candy-level base overlaid by
// every matching `os_override:` tag section over the image's tag chain, most specific winning
// per key (file path, package repo name, service name, user, mount, var, path_append entry,
// export).
type ResolvedContent struct {
	Files        map[string]spec.File
	PackageRepos map[string]spec.PackageRepo
	PathAppend   []string
	Vars         map[string]string
	Services     map[string]spec.Service
	Users        map[string]spec.User
	Mounts       map[string]spec.MountPoint
	Exports      map[string]spec.Export
}

// ResolveContent resolves a candy's #Content for img over CascadeTagChain(img). The base is the
// candy's own #Content: the CandyReader accessors (File/Service/Vars/EnvConfig/Mounts) plus the
// image-independent base section (PackageBaseSection, which carries user/export/package_repo and
// the whole base #Content from the loader). A nil img resolves the base alone.
func ResolveContent(layer CandyModel, img *ResolvedBox) ResolvedContent {
	var out ResolvedContent
	if layer == nil {
		return out
	}
	if files := layer.File(); len(files) > 0 {
		out.Files = make(map[string]spec.File, len(files))
		for k, v := range files {
			out.Files[k] = v
		}
	}
	if services := layer.Service(); len(services) > 0 {
		out.Services = make(map[string]spec.Service, len(services))
		for k, v := range services {
			out.Services[k] = v
		}
	}
	if vars := layer.Vars(); len(vars) > 0 {
		out.Vars = make(map[string]string, len(vars))
		for k, v := range vars {
			out.Vars[k] = v
		}
	}
	if env, _ := layer.EnvConfig(); env != nil && len(env.PathAppend) > 0 {
		out.PathAppend = append([]string(nil), env.PathAppend...)
	}
	for _, mp := range layer.Mounts() {
		if mp.Name == "" {
			continue
		}
		if out.Mounts == nil {
			out.Mounts = make(map[string]spec.MountPoint)
		}
		out.Mounts[mp.Name] = spec.MountPoint{
			Path:     spec.GuestPath(mp.Path),
			Lease:    mp.Lease,
			Writable: mp.Writable,
			Pull:     mp.Pull,
		}
	}
	// The base section is the least-specific level, like the OS package cascade.
	if base := layer.TagSection(PackageBaseSection); base != nil {
		out.applySection(base)
	}
	if img != nil {
		for _, tag := range slices.Backward(CascadeTagChain(img)) { // least → most specific
			if cfg := layer.TagSection(tag); cfg != nil {
				out.applySection(cfg)
			}
		}
	}
	return out
}

// applySection overlays one tag section onto the resolved content, most specific winning per key.
func (r *ResolvedContent) applySection(cfg *TagPkgConfig) {
	if cfg == nil {
		return
	}
	overlayMap(&r.Files, cfg.File)
	overlayMap(&r.PackageRepos, cfg.PackageRepo)
	overlayMap(&r.Vars, cfg.Vars)
	overlayMap(&r.Services, cfg.Service)
	overlayMap(&r.Users, cfg.User)
	overlayMap(&r.Mounts, cfg.Mount)
	overlayMap(&r.Exports, cfg.Export)
	r.PathAppend = mergePathAppend(r.PathAppend, cfg.PathAppend)
}

// overlayMap copies src over *dst, creating *dst on first use.
func overlayMap[K comparable, V any](dst *map[K]V, src map[K]V) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[K]V, len(src))
	}
	for k, v := range src {
		(*dst)[k] = v
	}
}

// mergePathAppend unions path_append entries in least → most specific order, each entry present
// once (an entry declared at a more specific level wins over the same entry at a less specific
// one).
func mergePathAppend(dst, src []string) []string {
	for _, p := range src {
		if !slices.Contains(dst, p) {
			dst = append(dst, p)
		}
	}
	return dst
}

// ResolveEnvConfig returns the candy's env config for img: the base `env:` vars and the PATH
// appends resolved over the tag chain (`path_append:` is a #Content field and resolves with the
// rest of #Content). Nil when neither is declared.
func ResolveEnvConfig(layer CandyModel, img *ResolvedBox) *EnvConfig {
	if layer == nil {
		return nil
	}
	base, _ := layer.EnvConfig()
	content := ResolveContent(layer, img)
	if (base == nil || len(base.Vars) == 0) && len(content.PathAppend) == 0 {
		return nil
	}
	cfg := &EnvConfig{PathAppend: content.PathAppend}
	if base != nil && len(base.Vars) > 0 {
		cfg.Vars = make(map[string]string, len(base.Vars))
		for k, v := range base.Vars {
			cfg.Vars[k] = v
		}
	}
	return cfg
}
