package buildkit

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// config_resolve.go — the buildkit-typed half of Config's box-resolution logic (FLOOR-SLIM Unit
// 5, relocated from charly/config.go + charly/namespace.go). Every function here is a FREE
// FUNCTION taking *spec.Config as its first parameter — Go forbids a package outside a type's own
// package from adding methods to it, and ResolveBox/ResolveAllBox's signatures unavoidably touch
// buildkit's own *ResolvedBox (the embedding wrapper — BuilderMap/*DistroConfig/*BuilderConfig are
// CUE-sourced spec types), so they cannot be methods on spec.Config (spec is the bottom of the sdk
// dependency graph and must never import buildkit).
//
// Builder resolution (ResolveEffectiveBuilder/EffectiveBuilderForBox) is pure value over spec
// types + stdlib (maps/slices) with NO *ResolvedBox touch, so it lives in spec
// (spec/builder_resolve.go) as CONTRACT-layer computation. ResolveBox/ResolveAllBox below call
// spec.EffectiveBuilderForBox for the builder-map leg.
//
// Charly's own config.go keeps THIN WRAPPER free functions named identically (ResolveBox /
// ResolveAllBox) that fill the ONE LoadUnified-coupled fallback (loading the project's
// distro:/builder: vocabulary when the caller didn't supply it) before delegating here — the
// SAME "~35 STAY: LoadConfig/LoadConfigRaw + 2 fallback branches" the original scoping map
// identified; this file's ResolveBox/ResolveAllBox REQUIRE opts.DistroCfg/BuilderCfg to already
// be populated (no fallback, no LoadUnified anywhere in buildkit).

// ResolveOpts carries the box-resolution-relevant subset of charly's own (wider) ResolveOpts —
// projected in by charly's thin wrapper. IncludeDisabled/IncludeDisabledNames/RequestedBoxes are
// pure value/set fields; DistroCfg/BuilderCfg are the project's build vocabulary the caller must
// supply (charly's wrapper fills them via LoadBuildConfigForBox when absent). Charly-only fields
// that no function in this file reads (ExtraCandyRefs, InitCfg — consumed solely by
// charly/layers.go's ScanAllCandyWithConfigOpts) deliberately stay OUT of this type; charly's own
// ResolveOpts carries them alongside this projected subset.
type ResolveOpts struct {
	IncludeDisabled      bool            // skip the `enabled: false` check
	IncludeDisabledNames map[string]bool // when non-empty, scope IncludeDisabled to these names only
	// RequestedBoxes are the explicit build targets (`charly box build <name>`). A qualified name
	// here (e.g. `charly.arch-builder`) is pulled into the resolved set even when it isn't
	// reachable as a base/builder of a root image.
	RequestedBoxes []string
	DistroCfg      *DistroConfig
	BuilderCfg     *BuilderConfig
}

// ShouldIncludeDisabled reports whether name's disabled gate should be bypassed under opts.
func (opts ResolveOpts) ShouldIncludeDisabled(name string) bool {
	if !opts.IncludeDisabled {
		return false
	}
	if len(opts.IncludeDisabledNames) == 0 {
		return true
	}
	return opts.IncludeDisabledNames[name]
}

// ResolveBox resolves a single box's configuration by applying defaults.
func ResolveBox(cfg *spec.Config, name string, calverTag string, dir string, opts ResolveOpts) (*ResolvedBox, error) {
	// Namespace-aware entry: a qualified name (e.g. `charly.arch-builder`, `cachyos.cachyos`)
	// resolves inside the Config of the namespace that owns it, where its base:/builder: refs are
	// relative. This mirrors ResolveBoxRef's descent so that EVERY ResolveBox caller is
	// namespace-aware through this single chokepoint instead of each re-implementing (or
	// omitting) the descent.
	if ns, rest, ok := spec.SplitNamespaceRef(name); ok {
		sub, found := cfg.Namespaces[ns]
		if !found {
			return nil, fmt.Errorf("import namespace %q not found (resolving image %q)", ns, name)
		}
		return ResolveBox(sub, rest, calverTag, dir, opts)
	}
	img, ok := cfg.BoxConfig(name)
	if !ok {
		return nil, fmt.Errorf("box %q not found in charly.yml", name)
	}
	if !img.IsEnabled() && !opts.ShouldIncludeDisabled(name) {
		return nil, fmt.Errorf("image %q is disabled (pass --include-disabled to operate on it without flipping authored config)", name)
	}

	resolved := &ResolvedBox{
		ResolvedBox: spec.ResolvedBox{
			Name: name,
			// The authored box `version:` and the derived ResolvedBox.version are GONE
			// (the schema-versioning removal cutover); the image's identity is its
			// effective_version (source candy git tags) + the build CalVer tag.
			// Box-authored OCI packaging (entrypoint/cmd baked into the image's OCI
			// config — opt-in, empty by default). Box-authored, NOT inherited from
			// base, exactly like env/security. Consumed by the Containerfile emitter.
			Entrypoint: img.Entrypoint,
			Cmd:        img.Cmd,
			// boxes author no status; the effective rung (worst-of-candy-chain) is computed at
			// generate time for the ai.opencharly.status label. resolveStatus("") always returned
			// "testing" (charly's generate.go) — inlined directly since resolveStatus itself stays
			// charly-core-only (used by other status collection paths this move doesn't touch).
			Status:     "testing",
			Info:       firstDescriptionLine(img.Description),
			CheckLevel: kit.ResolveCheckLevel(img.CheckLevel),
		},
	}

	src, chain, err := resolveBase(cfg, resolved, img, name)
	if err != nil {
		return nil, err
	}
	img = withBaseFields(img, chain)

	resolvePlatforms(resolved, img)

	resolveTag(resolved, img, calverTag)

	// Resolve registry: the document's effective default.image_registry, else "" (DESIGN
	// D-CANDY-10): nothing else names where a box is published, so a box has no registry of its
	// own. The effective value — the local document's default over the project's — is core's
	// linker's to resolve (D-DEF-3); this reads the value the config it is handed carries.
	if cfg.Default != nil {
		resolved.Registry = string(cfg.Default.ImageRegistry)
	}

	if err := applyOrigin(resolved, img, src); err != nil {
		return nil, err
	}

	// Build unified Tags for task matching: ["all"] + Distro + BuildFormats
	resolved.Tags = append([]string{"all"}, resolved.Distro...)
	resolved.Tags = append(resolved.Tags, resolved.BuildFormats...)

	// Candies are not inherited, they're image-specific.
	// Strip @ prefix and :version suffixes — candy map keys use bare refs.
	candies := BoxCandies(spec.LeafName(name), img)
	resolved.Candy = make([]string, len(candies))
	for i, ref := range candies {
		resolved.Candy[i] = spec.BareCandyRef(ref)
	}

	// Ports are NOT resolved here — they are inherited from the candy chain at OCI-label emission
	// + inspect time, since ResolveBox has no candy map. Boxes no longer declare ports.

	// Resolve user: box or its base -> "user". A box's own fields are never defaulted by its
	// document (DESIGN D-DEF-2): a shared value comes from the box it starts from.
	resolved.User = img.User
	if resolved.User == "" {
		resolved.User = "user"
	}

	// Resolve UID / GID: box or its base -> 1000.
	resolved.UID = intOr(img.UID, 1000)
	resolved.GID = intOr(img.GID, 1000)

	// Merge config: the image's own, or nil.
	resolved.Merge = img.Merge

	// Builder resolution flows through the ONE canonical function so it can't diverge across
	// commands (build/generate/inspect via ResolveBox, `charly deploy add`'s synthetic host/VM
	// image, and the remote-ref fetch walk all call spec.EffectiveBuilderForBox): the box's
	// `build_with:` overlaid on its origin chain's (DESIGN D-IR-7).
	resolved.Builder = spec.EffectiveBuilderForBox(cfg, name, img)

	// BuilderCapabilities: the build-time managers the image can build, the keys of its resolved
	// builder map.
	resolved.BuilderCapabilities = builderCapabilities(resolved.Builder)

	// Schema v4: DNS / Tunnel / Engine no longer resolve from image config — they are
	// deployment choices and flow through MergeDeployOntoMetadata → BoxMetadata directly.
	// (`acme_email` is gone from the contract entirely — opencharly/spec#379.)

	// VM configuration lives on `kind: vm` entities in vm.yml, NOT on box: entries.

	// Network: the image's own, or "".
	resolved.Network = img.Network

	// Data image flag (the image's own).
	resolved.DataImage = img.DataImage

	// Home directory will be resolved later (after inspecting base image).
	if resolved.User == "root" {
		resolved.Home = "/root"
	} else {
		resolved.Home = fmt.Sprintf("/home/%s", resolved.User)
	}

	// Compute full tag.
	if resolved.Registry != "" {
		resolved.FullTag = fmt.Sprintf("%s/%s:%s", resolved.Registry, name, resolved.Tag)
	} else {
		resolved.FullTag = fmt.Sprintf("%s:%s", name, resolved.Tag)
	}

	resolved.DistroConfig = opts.DistroCfg
	resolved.BuilderConfig = opts.BuilderCfg
	if opts.DistroCfg != nil {
		resolved.DistroDef = opts.DistroCfg.ResolveDistro(resolved.Distro)
	}

	// Reconcile user_policy against the base_user the os node of the box's source declares
	// (DESIGN §16.4). Updates resolved.User/UID/GID/Home when adopting so all downstream
	// substitution (${USER}, ${HOME}, COPY --chown, sudoers writes) sees the adopted identity.
	policy := img.UserPolicy
	if policy == "" {
		policy = "auto"
	}
	var baseUser *spec.Name
	if src != nil && src.Os.Base_user != "" {
		bu := src.Os.Base_user
		baseUser = &bu
	}
	adopt := func(name spec.Name) {
		// base_user names the account the os adopts (DESIGN §16.4). The uid and gid keep the
		// values the box config and image resolved — they are the image's facts — while the
		// home follows the adopted name, the path the build and cloud-init paths address.
		resolved.User = string(name)
		if resolved.User == "root" {
			resolved.Home = "/root"
		} else {
			resolved.Home = fmt.Sprintf("/home/%s", resolved.User)
		}
		resolved.UserAdopted = true
	}
	userExplicitlySet := img.User != ""
	switch policy {
	case "adopt":
		if baseUser == nil {
			if src == nil {
				return nil, fmt.Errorf("box %s: user_policy: adopt requires a source whose os node declares base_user", name)
			}
			return nil, fmt.Errorf("box %s: user_policy: adopt requires its os node %q to declare base_user", name, src.OsName)
		}
		adopt(*baseUser)
	case "auto":
		if baseUser != nil && !userExplicitlySet {
			adopt(*baseUser)
		}
	case "create":
		// no-op — resolved.User/UID/GID/Home already reflect the image config + hardcoded
		// fallback, and the bootstrap preamble (deploykit.Generator.WriteBootstrap) will useradd.
	default:
		return nil, fmt.Errorf("image %s: unknown user_policy %q (expected auto, adopt, or create)", name, policy)
	}

	return resolved, nil
}

// firstDescriptionLine returns d's first line (trimmed), or "" — byte-identical to
// deploykit.DescriptionInfo. Duplicated here (rather than imported) because deploykit imports
// buildkit, so the reverse import is a cycle; both copies are pure, tiny, and kept in lockstep.
func firstDescriptionLine(d string) string {
	d = strings.TrimSpace(d)
	if d == "" {
		return ""
	}
	if before, _, ok := strings.Cut(d, "\n"); ok {
		return strings.TrimSpace(before)
	}
	return d
}

// resolveBase resolves a box's starting point: its from: chain of boxes ends at a source, and
// the source's origin fixes the base (DESIGN §14.1, §16.3). A data image starts from scratch.
// It returns the resolved source (nil for a data image) so the caller can take its os, and the
// boxes the box starts from, nearest first.
func resolveBase(cfg *spec.Config, resolved *ResolvedBox, img spec.BoxConfig, name string) (*sourceOrigin, []spec.BoxConfig, error) {
	if string(img.From) == "" {
		if img.DataImage {
			resolved.Base = "scratch"
			resolved.IsExternalBase = true
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("box %s: from: names no source or box (a data image sets data_image: true)", name)
	}
	terminal, tcfg, chain, err := resolveFromChain(cfg, name)
	if err != nil {
		return nil, nil, err
	}
	if terminal == "" {
		return nil, nil, fmt.Errorf("box %s: its from: chain ends at a box with no from", name)
	}
	src, ok, err := lookupSource(tcfg, terminal)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, fmt.Errorf("box %s: from %q names neither a box nor a source of the project", name, terminal)
	}
	if direct := string(img.From); direct != terminal {
		// The box starts from another box, which is built first: its image is the base. The os of
		// the source at the end of the chain still gives the cascade and the format.
		resolved.Base = direct
		resolved.IsExternalBase = false
		return &src, chain, nil
	}
	switch src.Origin {
	case sourceOriginOci:
		resolved.Base = src.Oci
		resolved.IsExternalBase = true
	case sourceOriginBootstrap:
		// A root filesystem bootstrapped from scratch by a builder node.
		resolved.Base = "scratch"
		resolved.From = "builder:" + src.BootstrapBuilder
		resolved.BootstrapBuilderImage = src.BootstrapBuilder
		resolved.IsExternalBase = true
	case sourceOriginDisk, sourceOriginIso:
		return nil, nil, fmt.Errorf("box %s: from source %q is a %s origin; an image built from a disk or iso source is not resolved yet", name, terminal, src.Origin)
	default:
		return nil, nil, fmt.Errorf("box %s: from source %q has origin %q", name, terminal, src.Origin)
	}
	return &src, chain, nil
}

// withBaseFields gives a box the platforms, the tag and the account it does not write itself, from
// the nearest box of its from: chain that writes them (DESIGN D-DEF-2).
func withBaseFields(img spec.BoxConfig, chain []spec.BoxConfig) spec.BoxConfig {
	for _, base := range chain {
		if len(img.Platforms) == 0 {
			img.Platforms = base.Platforms
		}
		if img.Tag == "" {
			img.Tag = base.Tag
		}
	}
	nearest := slices.IndexFunc(chain, WritesAccount)
	if nearest < 0 {
		return img
	}
	// The account is one value: a name from one box and a uid from another name two accounts.
	base := chain[nearest]
	switch {
	case !WritesAccount(img):
		img.User, img.UID, img.GID, img.UserPolicy = base.User, base.UID, base.GID, base.UserPolicy
	case img.User != "" && img.User == base.User:
		// The same name is the same account: the image has it with the base's uid and gid.
		if img.UID == nil {
			img.UID = base.UID
		}
		if img.GID == nil {
			img.GID = base.GID
		}
	}
	return img
}

// WritesAccount reports whether a box writes any part of the account it runs as.
func WritesAccount(img spec.BoxConfig) bool {
	return img.User != "" || img.UID != nil || img.GID != nil || img.UserPolicy != ""
}

// resolvePlatforms resolves a box's target platforms (box or its base -> linux/amd64+arm64).
func resolvePlatforms(resolved *ResolvedBox, img spec.BoxConfig) {
	resolved.Platforms = img.Platforms
	if len(resolved.Platforms) == 0 {
		resolved.Platforms = []string{"linux/amd64", "linux/arm64"}
	}
}

// resolveTag resolves a box's tag (box or its base -> "auto"), substituting the computed calver when "auto".
func resolveTag(resolved *ResolvedBox, img spec.BoxConfig, calverTag string) {
	resolved.Tag = img.Tag
	if resolved.Tag == "" {
		resolved.Tag = "auto"
	}
	// If tag is "auto", use the computed calver.
	if resolved.Tag == "auto" {
		resolved.Tag = calverTag
	}
}

// resolveFromChain walks a box's from: chain through the document's enabled boxes (DESIGN §14.1:
// a box starts from a box or a source). It returns the terminal ref and the config it lives in:
// the empty ref for a box with no from:, a source's name, or a ref naming neither. chain holds the
// boxes it passed, without the box itself, nearest first.
func resolveFromChain(cfg *spec.Config, name string) (terminal string, tcfg *spec.Config, chain []spec.BoxConfig, err error) {
	type nodeKey struct {
		cfg  *spec.Config
		name string
	}
	seen := map[nodeKey]bool{}
	curCfg, cur := cfg, name
	for {
		k := nodeKey{curCfg, cur}
		if seen[k] {
			return "", nil, nil, fmt.Errorf("box %s: from: chain cycles at %q", name, cur)
		}
		seen[k] = true
		img, ok := curCfg.BoxConfig(cur)
		if !ok {
			return "", nil, nil, fmt.Errorf("box %s: %q is not a box", name, cur)
		}
		next := string(img.From)
		if next == "" {
			return "", curCfg, chain, nil
		}
		b, sub, leaf, isBox := resolveBoxRef(curCfg, next)
		if !isBox {
			return next, curCfg, chain, nil
		}
		if !b.IsEnabled() {
			return "", nil, nil, fmt.Errorf("box %s: from %q is a disabled box", name, next)
		}
		chain = append(chain, b)
		curCfg, cur = sub, leaf
	}
}

// applyOrigin sets the box's distro cascade levels and build format from the os of the source at
// the end of its from: chain (DESIGN §14.2, D-SRC-2: the os fixes the package manager and the
// os_override: keys that match). A data image has neither.
func applyOrigin(resolved *ResolvedBox, img spec.BoxConfig, src *sourceOrigin) error {
	if src == nil {
		if !img.DataImage {
			return fmt.Errorf("box %s: no source at the end of its from: chain", resolved.Name)
		}
		return nil
	}
	resolved.Distro = append([]string(nil), src.TagChain...)
	resolved.BuildFormats = []string{src.Format}
	resolved.Pkg = src.Format // primary format for cache mounts
	return nil
}

// builderCapabilities returns the build-time managers a resolved builder map names, sorted.
func builderCapabilities(b BuilderMap) []string {
	if len(b) == 0 {
		return nil
	}
	out := make([]string, 0, len(b))
	for manager := range b {
		out = append(out, manager)
	}
	sort.Strings(out)
	return out
}

// ResolveAllBox resolves all enabled images in the config. opts.IncludeDisabled extends the
// working set to images marked enabled: false (the build verb's `--include-disabled` flag flips
// this for one-off operational rebuilds without modifying authored config). REQUIRES
// opts.DistroCfg/BuilderCfg to be pre-populated (charly's ResolveAllBox wrapper fills them).
func ResolveAllBox(cfg *spec.Config, calverTag string, dir string, opts ResolveOpts) (map[string]*ResolvedBox, error) {
	resolved := make(map[string]*ResolvedBox)
	for _, name := range cfg.AllBoxNames() {
		img, _ := cfg.BoxConfig(name)
		if !img.IsEnabled() && !opts.ShouldIncludeDisabled(name) {
			continue
		}
		ri, err := ResolveBox(cfg, name, calverTag, dir, opts)
		if err != nil {
			return nil, err
		}
		resolved[name] = ri
	}
	// Pull in any explicitly-requested namespace-qualified targets BEFORE base resolution.
	// resolveNamespacedBases is reachability-scoped (it only follows bases/builders of root
	// images); an on-demand target like `charly box build charly.arch-builder` must be pulled
	// explicitly so it lands in the resolved map under its fully-qualified key.
	for _, name := range opts.RequestedBoxes {
		if _, _, qualified := spec.SplitNamespaceRef(name); !qualified {
			continue
		}
		if _, done := resolved[name]; done {
			continue
		}
		if err := pullNamespacedBox(cfg, name, "", calverTag, dir, opts, resolved); err != nil {
			return nil, err
		}
	}
	if err := resolveNamespacedBases(cfg, resolved, calverTag, dir, opts); err != nil {
		return nil, err
	}
	return resolved, nil
}

// intOr returns *value, or fallback when value is nil.
func intOr(value *int, fallback int) int {
	if value != nil {
		return *value
	}
	return fallback
}

// resolveNamespacedBases pulls every namespace-qualified base referenced by the already-resolved
// local image set into `out` (keyed by the fully-qualified name), resolving each within its own
// namespace context. Iterates to a fixpoint because a pulled-in image may itself reference a
// (deeper) namespaced base.
func resolveNamespacedBases(cfg *spec.Config, out map[string]*ResolvedBox, calverTag, dir string, opts ResolveOpts) error {
	for {
		var todo []string
		add := func(ref string) {
			if _, ok := out[ref]; ok {
				return
			}
			if _, _, qualified := spec.SplitNamespaceRef(ref); qualified {
				todo = append(todo, ref)
			}
		}
		for _, ri := range out {
			if !ri.IsExternalBase {
				add(ri.Base)
			}
			// Qualified builder refs are pulled in so the generator can resolve the builder
			// stage's FROM — but ONLY for images that actually have candies to build.
			if len(ri.Candy) > 0 {
				for _, b := range ri.Builder.AllBuilder() {
					add(b)
				}
			}
		}
		if len(todo) == 0 {
			return nil
		}
		for _, qref := range todo {
			if _, ok := out[qref]; ok {
				continue
			}
			if err := pullNamespacedBox(cfg, qref, "", calverTag, dir, opts, out); err != nil {
				return err
			}
		}
	}
}

// pullNamespacedBox resolves `ref` (possibly qualified, relative to base Config `from`) and
// stores it in `out` under its fully-qualified key (keyPrefix + descended namespaces + leaf).
// Re-keys the entry's own internal base so the build graph references the fully-qualified
// ancestor, and recurses to pull that ancestor too.
func pullNamespacedBox(from *spec.Config, ref, keyPrefix, calverTag, dir string, opts ResolveOpts, out map[string]*ResolvedBox) error {
	cur := from
	prefix := keyPrefix
	for {
		ns, rest, qualified := spec.SplitNamespaceRef(ref)
		if !qualified {
			break
		}
		child, ok := cur.Namespaces[ns]
		if !ok {
			return fmt.Errorf("import namespace %q not found (resolving %q)", ns, keyPrefix+ref)
		}
		cur = child
		prefix += ns + "."
		ref = rest
	}
	fullKey := prefix + ref
	if _, ok := out[fullKey]; ok {
		return nil
	}
	if _, ok := cur.Box[ref]; !ok {
		return fmt.Errorf("imported image %q not found in namespace", fullKey)
	}
	ri, err := ResolveBox(cur, ref, calverTag, dir, opts)
	if err != nil {
		return fmt.Errorf("resolving imported image %q: %w", fullKey, err)
	}
	// Re-qualify EVERY by-name ref to another image that the build graph later resolves. A pulled
	// image's refs are namespace-relative to `cur` (the namespace it was authored in); left
	// untouched they get re-resolved from the ROOT config — where `cur`'s own namespaces don't
	// exist — yielding `import namespace "charly" not found`. Prefixing with prefix
	// (`charly.arch-builder` → `selkies.charly.arch-builder`) makes each ref resolvable from root
	// AND matches the key pullNamespacedBox stores the target under.
	requalify := func(r string) string {
		if r == "" {
			return r
		}
		return prefix + r
	}
	if len(ri.Builder) > 0 {
		rk := make(BuilderMap, len(ri.Builder))
		for format, b := range ri.Builder {
			rk[format] = requalify(b)
		}
		ri.Builder = rk
	}
	ri.BootstrapBuilderImage = requalify(ri.BootstrapBuilderImage)
	if ri.IsExternalBase {
		out[fullKey] = ri
		return nil
	}
	// Internal base within `cur` — re-qualify it (drives the recursion below), store, recurse.
	origBase := ri.Base
	ri.Base = requalify(origBase)
	out[fullKey] = ri
	return pullNamespacedBox(cur, origBase, prefix, calverTag, dir, opts, out)
}
