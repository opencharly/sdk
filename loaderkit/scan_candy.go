package loaderkit

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

// scan_candy.go — the candy-scan MECHANISM (W9: the type-Candy + scan-machinery move). It reads
// a candy directory + its manifest and constructs the two envelope views DIRECTLY
// (spec.CandyModel + spec.CandyView) — the SAME resolved shape sdk/deploykit.NewSpecCandyModel
// already consumes to build a spec.CandyReader, so core never needs a concrete Candy struct
// again: candy/plugin-loader's ScanCandyManifest seam calls ScanCandyManifest below and returns
// the two views; the host wraps them via NewSpecCandyModel.
//
// The derived-logic branches below (bake_plugin→require implication, package-section derivation
// from the signed `package:`/`package_repo:`/`os_override:` content, port protocol-suffix
// normalization) are genuine business logic, not field-copying.

// ScanCandyManifest scans a single candy DIRECTORY (the `from:`-directory / legacy-discovered-candy
// path) and returns its two resolved envelope views. Named distinctly from the ESTABLISHED exported
// charly.ScanCandy(dir) (the whole-project scan-all-candies entry point) to avoid confusion between
// the two similarly-shaped-but-different scans while both exist side by side during the cutover.
// parseDoc is the injected per-document parse seam (charly's parseCandyYAML — registry-coupled, so
// it stays host-side; see the CandyScanner interface doc in sdk/spec/loader_seam.go).
func ScanCandyManifest(path, name, manifestName string, parseDoc func(path string) (*spec.CandyYAML, []spec.WordUse, error)) (spec.CandyModel, spec.CandyView, spec.CandyRefs, error) {
	sc, err := scanCandyDir(path, name, manifestName, parseDoc)
	return sc.Model, sc.View, sc.Refs, err
}

// scanCandyDir is ScanCandyManifest's scan in the form the candy scans carry: with the manifest it
// read and the plugin words that manifest writes.
func scanCandyDir(path, name, manifestName string, parseDoc func(path string) (*spec.CandyYAML, []spec.WordUse, error)) (spec.ScannedCandy, error) {
	yamlPath := filepath.Join(path, manifestName)
	var sc spec.ScannedCandy
	var ly *spec.CandyYAML
	if kit.FileExists(yamlPath) {
		parsed, words, err := parseDoc(yamlPath)
		if err != nil {
			return spec.ScannedCandy{}, fmt.Errorf("parsing %s: %w", manifestName, err)
		}
		ly = parsed
		sc.Manifest, sc.Words = yamlPath, words
	}
	var err error
	if sc.Model, sc.View, sc.Refs, err = scanFromParsed(name, path, ly); err != nil {
		return spec.ScannedCandy{}, err
	}
	return sc, nil
}

// ScanInlineCandy builds the two resolved envelope views + the rich pre-qualification refs for a
// candy declared INLINE in a unified charly.yml (no separate manifest file — ly is already the
// parsed body). sourceDir is the charly.yml's own directory (an inline candy's SourceDir always
// equals its declaring file's dir). Mirrors the pre-move charly/unified.go synthesizeInlineCandy,
// which called the SAME populateCandyFromYAML + fs-probe pair scanCandy did — the two paths can
// never drift because they share this one function.
func ScanInlineCandy(name, sourceDir string, ly *spec.CandyYAML) (spec.CandyModel, spec.CandyView, spec.CandyRefs, error) {
	return scanFromParsed(name, sourceDir, ly)
}

// ScanRemoteCandy scans specific candies out of a downloaded remote repository directory — only
// the bare refs in wantRefs (each "github.com/org/repo/candy/name" form, keyed by that same bare
// ref in the returned map). Ported verbatim from the pre-move charly/layers.go ScanRemoteCandy: for
// each wanted ref, ScanCandyManifest the candy dir, then set the resulting CandyView's
// Remote/RepoPath/SubPathPrefix (the post-scan "construct-then-mutate" step scan-time cannot do
// itself — a candy doesn't know it's REMOTE until the fetch layer resolves it there) and qualify
// its plain-name sibling deps (QualifyRemoteSiblingDeps) so the dependency graph + validator can
// resolve a remote candy's transitive deps against siblings pulled from the same repo, without
// per-call-site repo-path plumbing.
func ScanRemoteCandy(repoDir, repoPath string, wantRefs map[string]bool, parseDoc func(path string) (*spec.CandyYAML, []spec.WordUse, error)) (map[string]spec.ScannedCandy, error) {
	out := make(map[string]spec.ScannedCandy, len(wantRefs))

	for bareRef := range wantRefs {
		// A repo-root ref (bareRef == repoPath) to a PROJECT repo (a repo whose root
		// charly.yml is a project file, not a candy manifest) must provide EVERY candy
		// the repo owns — the "charly.yml is everything at once" contract. Scan the
		// repo's candy/ dir and return all candies found there.
		if bareRef == repoPath {
			if candies, err := scanRepoCandyDir(repoDir, repoPath, parseDoc); err == nil {
				for k, v := range candies {
					out[k] = v
				}
				continue
			}
			// Fall through: a root-level standalone candy (manifest at the repo root)
			// is still handled by the normal path below.
		}
		// Extract sub-path from bare ref: "github.com/org/repo/candy/name" -> "candy/name".
		// A ref that IS the repo itself (no sub-path — the candy de-submodule cutover's
		// root-level standalone candy) yields an empty sub-path: the manifest lives at
		// the repo root. A ref NOT under repoPath at all (a typo) keeps the full ref as
		// the sub-path and fails the candyDir stat below — never silently mis-resolves.
		subPath := strings.TrimPrefix(bareRef, repoPath+"/")
		if bareRef == repoPath {
			subPath = ""
		}
		candyDir := filepath.Join(repoDir, subPath)

		// Derive name from last segment
		name := subPath
		if idx := strings.LastIndex(subPath, "/"); idx != -1 {
			name = subPath[idx+1:]
		}
		if name == "" {
			// Root-level candy (the candy de-submodule cutover): a standalone candy
			// repo's manifest lives at the repo root, so the ref's last path segment
			// IS the repo itself — the candy name is the repo's own name.
			name = path.Base(repoPath)
		}

		if _, err := os.Stat(candyDir); os.IsNotExist(err) {
			return nil, fmt.Errorf("remote candy %s not found at %s", bareRef, candyDir)
		}

		sc, err := scanCandyDir(candyDir, name, spec.UnifiedFileName, parseDoc)
		if err != nil {
			return nil, fmt.Errorf("scanning remote candy %s: %w", bareRef, err)
		}
		sc.View.Remote = true
		sc.View.RepoPath = repoPath
		// Compute sub-path prefix for sibling dep resolution (e.g. "candy/")
		if idx := strings.LastIndex(subPath, "/"); idx != -1 {
			sc.View.SubPathPrefix = subPath[:idx+1]
		}
		QualifyRemoteSiblingDeps(sc.View.RepoPath, sc.View.SubPathPrefix, &sc.Refs)

		out[bareRef] = sc
	}

	return out, nil
}

// scanRepoCandyDir scans a PROJECT repo's candy/ directory and returns every candy it
// owns, keyed by its bare ref ("github.com/org/repo/candy/<name>"). A project repo's
// root charly.yml is a project file (version/repo/import/discover + entity nodes), not
// a candy manifest — the candies live in candy/ subdirectories. This is the
// "charly.yml is everything at once" contract: a repo-root @github ref provides the
// whole repo's candy surface, exactly as the project loader's discover: path does for
// a local checkout.
//
// Returns an error when the repo has no candy/ dir (a root-level standalone candy repo
// — the caller falls through to the normal single-candy path).
func scanRepoCandyDir(repoDir, repoPath string, parseDoc func(path string) (*spec.CandyYAML, []spec.WordUse, error)) (map[string]spec.ScannedCandy, error) {
	candyRoot := filepath.Join(repoDir, "candy")
	entries, err := os.ReadDir(candyRoot)
	if err != nil {
		return nil, err
	}
	out := make(map[string]spec.ScannedCandy)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		candyDir := filepath.Join(candyRoot, name)
		manifest := filepath.Join(candyDir, spec.UnifiedFileName)
		if _, err := os.Stat(manifest); os.IsNotExist(err) {
			continue
		}
		sc, err := scanCandyDir(candyDir, name, spec.UnifiedFileName, parseDoc)
		if err != nil {
			// A subdirectory that is not a candy (e.g. a nested box/) is skipped —
			// only a directory carrying a charly.yml manifest is a candy.
			continue
		}
		sc.View.Remote = true
		sc.View.RepoPath = repoPath
		sc.View.SubPathPrefix = "candy/"
		QualifyRemoteSiblingDeps(sc.View.RepoPath, sc.View.SubPathPrefix, &sc.Refs)
		out[repoPath+"/candy/"+name] = sc
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no candies found in %s", candyRoot)
	}
	return out, nil
}

// scanFromParsed is the shared construction body: fs-probes + populateFromYAML + the partial
// #67 host-precomputed predicates — used by both ScanCandyManifest (file-based) and ScanInlineCandy
// (already-parsed). The returned spec.CandyRefs carries the RICH pre-qualification
// require:/candy:/bake_plugin: refs — CandyView.Require/.IncludedCandy and CandyModel.BakePlugin
// stay UNSET here (their bare-string FINAL form is written by the host's qualify-then-finalize
// step, mirroring the pre-move qualifyRemoteSiblingDeps → projectCandyView/projectCandyModel
// ordering — see spec.CandyRefs' doc comment in sdk/spec/loader_seam.go).
func scanFromParsed(name, sourceDir string, ly *spec.CandyYAML) (spec.CandyModel, spec.CandyView, spec.CandyRefs, error) {
	// The ACTUAL candy name is the node key in the manifest (ly.Name), which for a
	// root-level standalone candy repo can differ from the repo-path-derived name
	// (e.g. repo layer-versatiles-style owns the candy `versatiles-style`). The
	// derived name is only the map-key fallback; the logical name must be the node
	// key so bare-name refs (`versatiles-style` in a sibling's list) resolve.
	if ly != nil && ly.Name != "" {
		name = ly.Name
	}
	m := spec.CandyModel{Name: name, SourceDir: sourceDir}
	v := spec.CandyView{Name: name}

	// Install-file fs-probes (anchored at SourceDir, same as the pre-move scanCandy). These feed
	// HasInstallFiles below (host-precomputed on CandyModel — the #67 predicate-carrying pattern
	// every consumer already reads verbatim, so the probe result must be computed exactly here).
	// pixi.lock is NOT part of HasInstallFiles (matches the pre-move *Candy.HasInstallFiles() —
	// GetHasPixiLock() is a separate LIVE fs-probe specCandyAdapter runs at consumption time).
	hasPixiToml := kit.FileExists(filepath.Join(sourceDir, "pixi.toml"))
	hasPyprojectToml := kit.FileExists(filepath.Join(sourceDir, "pyproject.toml"))
	hasEnvironmentYml := kit.FileExists(filepath.Join(sourceDir, "environment.yml"))
	hasPackageJson := kit.FileExists(filepath.Join(sourceDir, "package.json"))
	hasCargoToml := kit.FileExists(filepath.Join(sourceDir, "Cargo.toml"))
	// mise is a builder like the others; its manifests were missing here, so a candy whose only
	// content was a mise.toml read as empty (opencharly/sdk#608). This list duplicates the builder
	// vocabulary's detect_file — removed with DESIGN's authoring form (opencharly/spec#417).
	hasMiseConfig := kit.FileExists(filepath.Join(sourceDir, "mise.toml")) || kit.FileExists(filepath.Join(sourceDir, ".tool-versions"))

	svcFiles, _ := filepath.Glob(filepath.Join(sourceDir, "*.service"))
	if len(svcFiles) > 0 {
		m.ServiceFiles = svcFiles
	}

	var refs spec.CandyRefs
	if ly != nil {
		var err error
		if refs, err = populateFromYAML(&m, &v, ly); err != nil {
			return spec.CandyModel{}, spec.CandyView{}, spec.CandyRefs{}, err
		}
	}

	// PARTIAL host-precomputed predicates (#67): every term computable from THIS candy alone
	// (fs-probes, package derivation). RunOps and HasInit are NOT scan-computable — RunOps
	// needs opInContext/VerbCatalog (registry-adjacent D-data the host still owns, task #39);
	// HasInit needs PopulateCandyInitSystem (cross-candy InitConfig resolution, run once after
	// EVERY candy is scanned). The host completes both booleans by OR-ing in those two missing
	// terms once it has computed them (boolean OR is associative — the two-stage composition is
	// byte-identical to computing the whole predicate in one pass; proven by the byte-parity spike).
	// A tag section carries the whole #Content (files, services, vars, …), not only packages;
	// package presence is read from the package-bearing fields, not from len(TagSections), and
	// tag content counts as content for graph admission.
	tagPackages, tagFiles, tagContent := tagContentPresence(m.TagSections)
	hasFormatPackages := len(m.TopPackages) > 0 || tagPackages
	m.HasInstallFiles = hasFormatPackages || tagFiles ||
		hasPixiToml || hasPyprojectToml || hasEnvironmentYml || hasPackageJson || hasCargoToml || hasMiseConfig
	m.HasContent = m.HasInstallFiles || m.Env != nil || len(m.Endpoint) > 0 || m.Route != nil ||
		len(v.Volumes) > 0 || len(v.Aliases) > 0 || len(m.Extract) > 0 || len(m.Data) > 0 ||
		len(m.ServiceFiles) > 0 || len(m.Service) > 0 || tagContent

	return m, v, refs, nil
}

// tagContentPresence reads the scan-time predicates from a candy's tag sections: whether any
// section carries a package-surface declaration, a file, or any #Content field.
func tagContentPresence(sections map[string]spec.TagPkgConfig) (hasPackages, hasFiles, hasContent bool) {
	for _, s := range sections {
		if len(s.Package) > 0 || len(s.Managers) > 0 || s.Raw["repo"] != nil ||
			s.Raw["copr"] != nil || s.Raw["options"] != nil || s.Raw["exclude"] != nil || s.Raw["module"] != nil {
			hasPackages = true
		}
		if len(s.File) > 0 {
			hasFiles = true
		}
		if len(s.File) > 0 || len(s.PathAppend) > 0 || len(s.Vars) > 0 ||
			len(s.Service) > 0 || len(s.User) > 0 || len(s.Mount) > 0 || len(s.Export) > 0 {
			hasContent = true
		}
	}
	return hasPackages, hasFiles, hasContent
}

// populateFromYAML fans the parsed manifest out onto the two envelope views — the direct
// composition of the pre-move populateCandyFromYAML (Candy field writes) with
// resolved_project_host.go's projectCandyModel/projectCandyView (Candy→view reads), skipping the
// concrete Candy hop entirely. Field-by-field parity with both pre-move functions combined.
// Returns the RICH pre-qualification require:/candy:/bake_plugin: refs (spec.CandyRefs) — NOT
// bare-stringed onto v.Require/v.IncludedCandy here (see scanFromParsed's doc comment): the host's
// later qualify-then-finalize step sets .Resolved on a remote candy's plain-name sibling deps
// BEFORE the final bare-string projection, so bare-stringing at scan time would silently drop it.
func populateFromYAML(m *spec.CandyModel, v *spec.CandyView, ly *spec.CandyYAML) (spec.CandyRefs, error) {
	v.Description = ly.Description
	v.Status = ly.Status
	// The candy's own declared need (D-CAP-6, D-HW-1), projected onto the resolved view; a nil
	// need yields the zero Need.
	v.Need = spec.Need(ly.Need)
	v.Info = deploykit.DescriptionInfo(ly.Description)
	v.IsPlugin = ly.Plugin != nil
	if ly.Plugin != nil {
		v.PluginSource = ly.Plugin.Source
		for _, cap := range ly.Plugin.Providers {
			v.PluginProviders = append(v.PluginProviders, string(cap))
		}
		// The declared inter-plugin dependencies, projected the SAME way as source +
		// providers (clause D: a projection of the plugin repo's own manifest), so the
		// host's requires gate reaches them through the resolved view.
		v.PluginRequires = append(v.PluginRequires, ly.Plugin.Requires...)
	}

	require := spec.ToCandyRefEntries(ly.Require)
	includedCandy := spec.ToCandyRefEntries(ly.Require)
	bakePlugin := spec.ToCandyRefEntries(ly.BakePlugin)

	// `bake_plugin: <ref>` IMPLIES `require: <ref>` (see charly/unified.go's pre-move comment for
	// the full EffectiveVersion rationale) — dedupe by bare (map-key) name. This happens BEFORE
	// qualification (matches the pre-move populateCandyFromYAML, which ran before
	// qualifyRemoteSiblingDeps), so a bake_plugin-implied require gets qualified right alongside
	// every other require: entry.
	for _, bp := range bakePlugin {
		already := false
		for _, req := range require {
			if req.Bare() == bp.Bare() {
				already = true
				break
			}
		}
		if !already {
			require = append(require, bp)
		}
	}

	if hasOpaqueMap(ly.Service) {
		m.Service = marshalOpaque(ly.Service, "the candy services")
	}
	for name := range ly.Service {
		v.ServiceNames = append(v.ServiceNames, name)
	}

	// A candy's own #Content (`file:` here; the rest lands in m.Env/m.Service/m.Vars/… below)
	// and its `os_override:` sections are the two levels of the content cascade.
	m.File = ly.File
	derivePackageSections(m, ly)

	// The distro tags the candy's os_override: sections declare, as the view carries them: a
	// consumer compiling for a venue that names this candy as its box (a `pod:`'s `from:`)
	// reads them.
	v.Distro = distroTags(m.TagSections)

	// The candy's endpoints (`provide: {endpoint: …}`, D-CAP-8), as the named #Endpoint the box
	// view, the label and the publication resolver share (D-PUB-1).
	endpoints, err := rawbody.Entries[spec.Endpoint](ly.Provide, "endpoint")
	if err != nil {
		return spec.CandyRefs{}, fmt.Errorf("candy %q: provide: %w", v.Name, err)
	}
	// The load does not fill the schema's defaults, and an endpoint is compared by its whole
	// address (D-VAL-15).
	for name, ep := range endpoints {
		if ep.Transport == "" {
			ep.Transport = defaultTransport()
			endpoints[name] = ep
		}
	}
	if len(endpoints) > 0 {
		m.Endpoint, v.Endpoints = endpoints, endpoints
	}

	if len(ly.Env) > 0 || len(ly.PathAppend) > 0 {
		env := ly.Env
		if env == nil {
			env = make(map[string]string)
		}
		m.Env = &spec.EnvConfig{Vars: env, PathAppend: ly.PathAppend}
	}

	if ly.Route != nil {
		route := &spec.RouteConfig{Host: ly.Route.Host, Port: fmt.Sprintf("%d", ly.Route.Port)}
		m.Route = route
		v.Route = route
	}

	// The model and the view carry the SAME authored value, encoded ONCE and shared: two
	// predicates over one value would be a duplicate check of the same fact. A mount is a MAP
	// (D-VOL-1) and an alias a list, so each uses the predicate for its own shape.
	if hasOpaqueMap(ly.Mount) {
		body := marshalOpaque(ly.Mount, "the candy mount map")
		m.Volumes, v.Volumes = body, body
	}
	if hasOpaqueSlice(ly.Alias) {
		body := marshalOpaque(ly.Alias, "the candy alias list")
		m.Aliases, v.Aliases = body, body
	}
	// data is the IR's third opaque body (after hook and extract), through the same crossing.
	if hasOpaqueSlice(ly.Data) {
		m.Data = marshalOpaque(ly.Data, "the candy data list")
	}
	m.Security = ly.Security
	// Three authored shapes cross the seam as opaque bytes (DESIGN.md 3.1, I1/D-SCH-7): the hook
	// (a POINTER, so `!= nil` is the right question), and the extract and data lists (SLICES, so
	// `len() > 0` — see hasOpaqueSlice). All go through the ONE marshalOpaque crossing.
	if hasOpaquePtr(ly.Hook) {
		m.Hook = marshalOpaque(ly.Hook, "the candy hook")
	}
	if hasOpaqueSlice(ly.Extract) {
		m.Extract = marshalOpaque(ly.Extract, "the candy extract list")
	}
	m.Step = ly.Step
	if hasOpaqueSlice(ly.Artifact) {
		m.Artifact = marshalOpaque(ly.Artifact, "the candy artifact list")
	}
	m.Capability = ly.Capability
	m.RequiresCapability = ly.RequiresCapability
	m.Secret = ly.SecretYAML
	m.EnvRequire = ly.EnvRequire
	m.EnvAccept = ly.EnvAccept
	m.SecretRequire = ly.SecretRequire
	m.SecretAccept = ly.SecretAccept
	m.MCPRequire = ly.MCPRequire
	m.MCPAccept = ly.MCPAccept
	v.EnvProvides = ly.EnvProvides
	v.MCPProvide = ly.MCPProvide
	v.AgentProvide = ly.AgentProvide
	v.TerminalProfiles = ly.TerminalProfiles
	m.Engine = string(ly.Engine)
	m.Vars = ly.Vars
	m.ExternalBuilder = ly.ExternalBuilder
	v.SubPathPrefix = "" // filled by the resolve projector for remote candies (#67), not at scan time
	m.Reboot = ly.Reboot
	m.Shell = ly.Shell
	m.Packaging = ly.Packaging
	if ly.Capability != nil {
		v.Capabilities = &spec.CandyCapabilitiesView{PreserveUser: ly.Capability.PreserveUser}
	}
	// v.HasInit is NOT set here — it needs PopulateCandyInitSystem's cross-candy InitConfig
	// resolution (see the ScanCandyManifest doc comment above), which runs once after every candy
	// in the project is scanned. The host sets it in that later pass.
	return spec.CandyRefs{Require: require, IncludedCandy: includedCandy, BakePlugin: bakePlugin}, nil
}

// QualifyRemoteSiblingDeps records, for a freshly-scanned remote candy, the fully-qualified
// "<repo>/<subpathprefix><dep>" map key of each plain-name require:/candy:/bake_plugin: dep — the
// same form the fetched-sibling scan keys under. It sets each ref's resolved key
// (CandyRefEntry.Resolved) and leaves CandyRefEntry.Raw intact, so the graph resolves on .Bare()
// (qualified) while the transitive fetch loop still keys on the original .Raw plain name. @-ref
// deps are left untouched — their bare path already resolves directly. Ported verbatim from the
// pre-move charly/layers.go qualifyRemoteSiblingDeps, retargeted at the CandyRefs carrier (the
// live *Candy's Require/IncludedCandy/BakePlugin fields this mutated in place pre-move).
func QualifyRemoteSiblingDeps(repoPath, subPathPrefix string, refs *spec.CandyRefs) {
	// A ROOT-LEVEL remote candy (the candy de-submodule cutover — a standalone candy
	// repo whose manifest lives at the repo root, SubPathPrefix "") has NO siblings:
	// qualifying a bare dep to repoPath+"/"+name would fabricate a wrong sibling path
	// (github.com/org/layer-python/pixi for a bare pixi dep). The bare name is left
	// untouched and resolves against the scan set (the local library or another
	// downloaded remote).
	if subPathPrefix == "" {
		return
	}
	qualify := func(list []spec.CandyRefEntry) {
		for i := range list {
			if !list[i].IsRemote() {
				list[i].Resolved = repoPath + "/" + subPathPrefix + list[i].Raw
			}
		}
	}
	qualify(refs.Require)
	qualify(refs.IncludedCandy)
	qualify(refs.BakePlugin)
}

// FinalizeCandyRefs moved to sdk/spec (spec.FinalizeCandyRefs) — charly core needs to reach it too,
// at the fix-point arbitration's final step, and core imports spec but never loaderkit
// (import-purity). See spec/candy_ref_entry.go.

// derivePackageSections is the SOLE populator of the package and per-tag content surface
// (m.TagSections + m.TopPackages) from the candy's `package:`, `package_repo:`, `#Content` and
// `os_override:` content.
//
// The authored set is one `#PackageSet`: a bare OS package name, or a `<manager>:<locator>`
// manager package (optionally a {name, config} mapping carrying that manager plugin's config).
// `#OsPackage` forbids `:`, so the first `:` is exactly the OS/manager discriminator — no
// second vocabulary is needed to split it (D-IR-5/D-IR-6). A manager package keeps its config
// in the section raw under `config` (the manager's own opaque shape, S10), never flattened to
// its name.
//
// Precedence follows the OS cascade: the candy-level OS packages are TopPackages (the existing
// always-included base), and candy-level manager packages/repositories land on the
// image-independent section deploykit.PackageBaseSection; each `os_override:` key (an exact os
// node name or its family) is a section of its own, and the resolver walks the image's distro
// chain least- then most-specific, so an exact node beats its family and both beat the base
// (DESIGN.md §16.1, D-SRC-2).
func derivePackageSections(m *spec.CandyModel, ly *spec.CandyYAML) {
	m.TopPackages = osPackageNames(ly.Package)

	ensureTag := func(tagKey string) spec.TagPkgConfig {
		if m.TagSections == nil {
			m.TagSections = map[string]spec.TagPkgConfig{}
		}
		cfg := m.TagSections[tagKey]
		if cfg.Raw == nil {
			cfg.Raw = map[string]any{}
		}
		return cfg
	}
	// setRaw records a non-nil extra into a section's Raw. The nil check is required: a nil
	// interface value marshals to `null`, and a Raw map that a resolved-project JSON round-trip
	// reads must carry only real values.
	setRaw := func(raw map[string]any, key string, val any) {
		if val == nil {
			return
		}
		if rv := reflect.ValueOf(val); rv.Kind() == reflect.Slice && rv.IsNil() {
			return
		}
		raw[key] = val
	}
	apply := func(tagKey string, content spec.Content) {
		cfg := ensureTag(tagKey)
		addPackages(&cfg.Package, osPackageNames(content.Package))
		cfg.Raw["package"] = cfg.Package
		for _, entry := range managedPackageEntries(content.Package) {
			addManagerPackage(&cfg, entry)
		}
		setRaw(cfg.Raw, "repo", packageRepoBlocks(content.PackageRepo))
		applyContent(&cfg, content)
		m.TagSections[tagKey] = cfg
	}

	// The candy-level #Content is the least-specific level of the cascade: its manager packages
	// and repositories keep landing on the image-independent section, and the rest of its
	// #Content lands there too (the carrier for user/export/package_repo, which have no separate
	// CandyReader accessor). A candy whose top-level content is OS packages alone grows no
	// extra section.
	if managed := managedPackageEntries(ly.Package); len(managed) > 0 || hasBaseContent(ly) {
		cfg := ensureTag(deploykit.PackageBaseSection)
		for _, entry := range managed {
			addManagerPackage(&cfg, entry)
		}
		setRaw(cfg.Raw, "repo", packageRepoBlocks(ly.PackageRepo))
		applyContent(&cfg, spec.Content{
			PackageRepo: ly.PackageRepo,
			File:        ly.File,
			PathAppend:  ly.PathAppend,
			Vars:        ly.Vars,
			Service:     ly.Service,
			User:        ly.User,
			Mount:       ly.Mount,
			Export:      ly.Export,
		})
		m.TagSections[deploykit.PackageBaseSection] = cfg
	}

	// Sorted iteration → deterministic regardless of Go map order. The authored key is used
	// VERBATIM: an `os_override:` key is an exact os node name or its family (DESIGN.md §16.1),
	// never a `distro-version` spelling to rewrite.
	osKeys := make([]string, 0, len(ly.OSOverride))
	for k := range ly.OSOverride {
		osKeys = append(osKeys, k)
	}
	kit.SortStrings(osKeys)
	for _, osKey := range osKeys {
		apply(osKey, ly.OSOverride[osKey])
	}
}

// distroTags lists the tag sections a candy declares, sorted, without the image-independent
// base section. The keys are the `os_override:` tags the candy authored.
func distroTags(sections map[string]spec.TagPkgConfig) []string {
	if len(sections) == 0 {
		return nil
	}
	out := make([]string, 0, len(sections))
	for k := range sections {
		if k == deploykit.PackageBaseSection {
			continue
		}
		out = append(out, k)
	}
	kit.SortStrings(out)
	return out
}

// osPackageNames returns the OS-package arm of a package set: every entry whose name carries no
// manager discriminator. (`#OsPackage` forbids `:`, so a colon means a `<manager>:<locator>`.)
func osPackageNames(entries []spec.PackageEntry) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if name := entry.Name(); name != "" && !strings.ContainsRune(name, ':') {
			out = append(out, name)
		}
	}
	return out
}

// managedPackageEntries returns the manager-package arm of a package set — the entries carrying
// a `<manager>:<locator>` name.
func managedPackageEntries(entries []spec.PackageEntry) []spec.PackageEntry {
	out := make([]spec.PackageEntry, 0, len(entries))
	for _, entry := range entries {
		if strings.ContainsRune(entry.Name(), ':') {
			out = append(out, entry)
		}
	}
	return out
}

// addManagerPackage records one `<manager>:<locator>` declaration on the tag section it was
// written under, so an image honours it only when its distro chain selects that tag (exact node,
// then family, then the candy-level base) — never merged into every image (opencharly/sdk#608).
// The locator loses the manager prefix (the builder installs the locator, not `aur:foo`); the
// manager's config is carried verbatim under Raw["config"], the manager plugin's own shape.
func addManagerPackage(cfg *spec.TagPkgConfig, entry spec.PackageEntry) {
	manager, locator, ok := strings.Cut(entry.Name(), ":")
	if !ok || manager == "" || locator == "" {
		return
	}
	if cfg.Managers == nil {
		cfg.Managers = map[string]spec.PackageSection{}
	}
	ms := cfg.Managers[manager]
	ms.FormatName = manager
	if ms.Raw == nil {
		ms.Raw = map[string]any{}
	}
	addPackages(&ms.Packages, []string{locator})
	ms.Raw["package"] = ms.Packages
	if managed := entry.Managed(); managed != nil && managed.Config != nil {
		ms.Raw["config"] = *managed.Config
	}
	cfg.Managers[manager] = ms
}

// packageRepoBlocks renders the authored `package_repo:` map (name -> {url, gpgkey}) into the
// repo-block list the build and deploy install contexts already consume (raw["repo"]), in name
// order so the rendered output is deterministic.
func packageRepoBlocks(repos map[string]spec.PackageRepo) []map[string]any {
	if len(repos) == 0 {
		return nil
	}
	names := make([]string, 0, len(repos))
	for name := range repos {
		names = append(names, name)
	}
	kit.SortStrings(names)
	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		repo := repos[name]
		block := map[string]any{"name": name, "url": string(repo.Url)}
		if repo.Gpgkey != "" {
			block["gpgkey"] = string(repo.Gpgkey)
		}
		out = append(out, block)
	}
	return out
}

// applyContent copies the typed #Content fields of an authored section onto its TagPkgConfig.
// Package and PackageRepo have their own package-surface writers (cfg.Package/cfg.Managers and
// Raw["repo"]); PackageRepo is ALSO carried typed so the content resolver reads the authored shape.
func applyContent(cfg *spec.TagPkgConfig, content spec.Content) {
	if len(content.PackageRepo) > 0 {
		cfg.PackageRepo = content.PackageRepo
	}
	if len(content.File) > 0 {
		cfg.File = content.File
	}
	if len(content.PathAppend) > 0 {
		cfg.PathAppend = append([]string(nil), content.PathAppend...)
	}
	if len(content.Vars) > 0 {
		cfg.Vars = content.Vars
	}
	if len(content.Service) > 0 {
		cfg.Service = content.Service
	}
	if len(content.User) > 0 {
		cfg.User = content.User
	}
	if len(content.Mount) > 0 {
		cfg.Mount = content.Mount
	}
	if len(content.Export) > 0 {
		cfg.Export = content.Export
	}
}

// hasBaseContent reports whether the candy level declares any #Content field other than its
// OS package list (which is TopPackages) and manager packages (handled separately).
func hasBaseContent(ly *spec.CandyYAML) bool {
	return len(ly.PackageRepo) > 0 || len(ly.File) > 0 || len(ly.PathAppend) > 0 ||
		len(ly.Vars) > 0 || len(ly.Service) > 0 || len(ly.User) > 0 ||
		len(ly.Mount) > 0 || len(ly.Export) > 0
}

// addPackages unions pkgs into *dst (dedup, first-seen order).
func addPackages(dst *[]string, pkgs []string) {
	seen := map[string]bool{}
	for _, p := range *dst {
		seen[p] = true
	}
	for _, p := range pkgs {
		if p != "" && !seen[p] {
			*dst = append(*dst, p)
			seen[p] = true
		}
	}
}
