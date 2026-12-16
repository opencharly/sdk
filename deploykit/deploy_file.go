package deploykit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/perhost"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// deploy_file.go -- the deploy STATE-MODEL load/save/merge/export body. It holds the PURE helpers
// (LoadDeployFile / RemoveBoxDeploy) and the state-model bodies -- LoadDeployConfig /
// SaveDeployConfig / LoadDeployConfigForRead / LoadDeployConfigForWrite / MergeDeployOntoMetadata /
// CleanDeployEntry / SaveDeployState / ExportAllBox -- plus the SaveDeployStateInput type
// (deploy_state.go) and the pure helpers (ScopeVolumesToDeployKey / DescriptionInfo /
// IsSameBaseBox / RemoveBySource / RemoveByExactSource / Named).
//
// ONE of these bodies reaches a core Mechanism the SDK cannot import — the unified LOADER
// (LoadUnified → uf.ProjectDeployConfig), reached through the DeployStateHost seam below
// (filled by charly at init). The process-shared deploy-config FLOCK is a kind-blind kit
// primitive (kit.AcquireFileLock) called directly; the deploy-kind-specific marshal (the
// struct-body → compact node-form transform)
// is the caller's responsibility, supplied as a callback to the kind-blind SaveDeployConfig
// shell. ExportAllBox takes the spec.ResolvedProject envelope the
// "resolved-project" HostBuild seam produces and projects the box-authored
// deploy-overlay fields into a DeployConfig — no live *Config graph. The per-host ledger is
// read/written by compiled-in command plugins via the config-resolve / config-persist host
// seams (the plugin-vm precedent); these bodies are the shared library those seams and the
// charly command family both call.

// StateHostMechanisms carries the ONE host-side Mechanism the state-file load/save bodies need
// but the SDK cannot import: the unified LOADER (LoadUnified → uf.ProjectDeployConfig), reached
// through LoadUnifiedDeployConfig. charly/ fills it at init (RegisterDeployStateHost); a plugin
// or SDK consumer that does not register it gets nil-safe no-ops from the write paths (the read
// paths fall back to the kit-only file path when the seam is absent).
//
// E/M justification (the kernel/plugin boundary law): LoadUnifiedDeployConfig is a kind-blind
// MECHANISM (M) — it loads ANY per-host charly.yml through the unified loader and returns its
// ProjectDeployConfig, never branching on a deploy kind. It lives in the seam (not in deploykit
// directly) ONLY because the LoadUnified orchestration has not yet relocated to sdk/loaderkit:
// once that lands, plugin-fleet calls loaderkit.LoadUnified directly and this seam goes entirely.
// The deploy-kind-specific marshal is NOT here -- it is the caller's responsibility, supplied as
// a callback to SaveDeployConfig (a kind-blind file shell). This seam field is removed when the
// LoadUnified orchestration lands.
type StateHostMechanisms struct {
	// LoadUnifiedDeployConfig loads a per-host charly.yml configDir through the unified
	// loader and returns its ProjectDeployConfig (or nil, nil when absent / empty).
	LoadUnifiedDeployConfig func(configDir string) (*DeployConfig, error)
}

// DeployStateHost is the seam charly fills at init. Nil-safe: the write paths (SaveDeployState /
// CleanDeployEntry) no-op when it is nil; LoadDeployConfig returns (nil, nil) (absent file) so
// the read-only validate/inspect paths work without a registration. A plugin/SDK consumer that
// never writes the per-host ledger leaves it nil.
var DeployStateHost *StateHostMechanisms

// RegisterDeployStateHost is the charly init hook (called once from package main at startup).
func RegisterDeployStateHost(h *StateHostMechanisms) {
	if h != nil {
		DeployStateHost = h
	}
}

// LoadDeployConfig reads the per-host deploy overlay (~/.config/charly/charly.yml) through the
// unified loader — the SAME LoadUnified path as every project charly.yml. Returns nil, nil if
// the file doesn't exist. The LoadUnified hop reaches core through
// DeployStateHost.LoadUnifiedDeployConfig.
//
// ctx is REQUIRED: it carries the invocation's RunEnv (spec.WithRunEnv) so a concurrent
// in-process bed roster reads its OWN overlay rather than the operator's process env. There is no
// trailing-variadic form that falls back to the process env when omitted -- that was the fail-open
// default -- so every caller (in-tree and any out-of-tree plugin consumer) that omits ctx fails
// to compile.
//
// Every transform the old bespoke parser did — the `images:` legacy-key reject, the
// deployment-tree / required-box: / preemptible / ephemeral-naming validation, and the
// ephemeral→disposable auto-promotion — runs INSIDE LoadUnified (its version gate + the
// deploy-validation block subsume the legacy check; the ephemeral/naming validators +
// promotion were consolidated there so a PROJECT charly.yml's inline deploy: entries get them
// too — R3, one path).
func LoadDeployConfig(ctx context.Context) (*DeployConfig, error) {
	path, err := kit.DefaultDeployConfigPath(ctx)
	if err != nil {
		return nil, nil
	}
	configDir := filepath.Dir(path)

	// Host-file-existence guard: a host still on the legacy `deploy.yml` filename would
	// otherwise silently lose its overlay (LoadUnified reads charly.yml only when the project
	// is already at HEAD). Fail loud with the migration hint — mirrors the old
	// hasLegacyImagesKey safety.
	if legacy := filepath.Join(configDir, "deploy.yml"); kit.FileExists(legacy) && !kit.FileExists(path) {
		return nil, fmt.Errorf(
			"per-host deploy overlay at %s uses the legacy `deploy.yml` filename — rename it to charly.yml (the unified per-host config)",
			legacy,
		)
	}

	if DeployStateHost == nil || DeployStateHost.LoadUnifiedDeployConfig == nil {
		return nil, nil
	}
	dc, err := DeployStateHost.LoadUnifiedDeployConfig(configDir)
	if err != nil {
		return nil, err
	}
	if dc != nil {
		return dc, nil
	}
	// A present-but-empty config still returns a non-nil DeployConfig (matching the old
	// bespoke parser), so callers that range/index dc.Deploy without a nil guard keep working
	// after an overlay's last entry is removed.
	return &DeployConfig{}, nil
}

// DeployConfigSaveOption tunes ONE SaveDeployConfig write. Variadic so no existing caller changes.
type DeployConfigSaveOption func(*deployConfigSaveOptions)

type deployConfigSaveOptions struct {
	pruneEmptyProvides bool
}

// PruneEmptyProvides makes the write DELETE a top-level `provides:` section that the config no
// longer carries. It is for the REMOVAL path only (CleanDeployEntry), whose cleaner empties the
// lists and sets Provides=nil: without this, a nil Provides means "nothing to write" and the
// stale section survives on disk while the removal reports success (opencharly/sdk#634).
func PruneEmptyProvides() DeployConfigSaveOption {
	return func(o *deployConfigSaveOptions) { o.pruneEmptyProvides = true }
}

// SaveDeployConfig writes a DeployConfig to the standard charly.yml path. The kind-blind file
// shell: the provides directive, the
// caller-supplied per-entry node-form bodies, and the atomic tempfile+os.Rename write with a
// fail-safe re-check. The deploy-kind-specific marshal (the struct-body → compact node-form
// transform) is the caller's responsibility — supplied via marshalNode, which returns the
// MIGRATED node-form body for one DeployNode (the value placed under the entry's name key).
// This keeps SaveDeployConfig kind-blind: no per-kind map, no target-vocabulary switch, no
// deploy-kind-specific struct knowledge.
//
// failsafeRead is the config re-read the write path performs for its data-safety guard (below).
// A nil failsafeRead falls back to LoadDeployConfig — the DeployStateHost-backed host read, so
// an IN-PROCESS host caller passes nil and behaves exactly as before. A plugin caller that is
// NOT guaranteed to hold the charly-init DeployStateHost registration (an out-of-process
// command:deploy) passes its OWN loader-backed reader (loaderkit.LoadHostDeployConfigViaExecutor),
// so SaveDeployConfig does not depend on the DeployStateHost package var to re-check the on-disk
// file. Follows the marshalNode-param precedent: the host-coupled leg is injected, not hard-wired.
//
// NAMED EXIT for the nil-failsafeRead branch: it is DI serving the still-in-proc host callers
// (enc_probe / status_flat / vm state, RemoveVmDeployEntry), NOT a transitional shim — the
// migrated caller (command:deploy) already never passes nil. The nil path dies when the LAST of
// those host callers migrates plugin-side in its own deferred cone (enc floor / check-cone).
//
// THE LOCK: this is the lock-held writer of the per-host config, not a bare one. Its runtime caller
// is MutateDeployConfig (below), which holds deploykit's cycle lock — perhost.Lock, the SAME
// `<path>.lock` every other per-host writer takes (the git-ref cache, the install ledger, the system
// populator). It therefore writes through perhost.Apply, the shared atomic mechanics, and does NOT
// acquire the lock again: flock is per-open-file-description, so a second acquire in the same
// process would wait for the first and fail at perhost.LockWait.
func SaveDeployConfig(dc *DeployConfig, marshalNode func(name string, node *DeployNode) (*yaml.Node, error), failsafeRead func() (*DeployConfig, error), ctx context.Context, opts ...DeployConfigSaveOption) error {
	var so deployConfigSaveOptions
	for _, o := range opts {
		o(&so)
	}
	path, err := kit.DefaultDeployConfigPath(ctx)
	if err != nil {
		return fmt.Errorf("determining deploy config path: %w", err)
	}
	if marshalNode == nil {
		return fmt.Errorf("SaveDeployConfig: marshalNode callback is nil (the deploy-kind-specific marshal is the caller's responsibility)")
	}
	if dc == nil {
		dc = &DeployConfig{}
	}
	// FAIL-SAFE (data-safety): refuse to clobber a present-but-currently-unloadable per-host
	// config. A writer that loaded through the error-swallowing LoadDeployConfigForRead path
	// holds a DEGRADED (empty) DeployConfig whenever the on-disk file fails the loader gate;
	// writing that degraded config would TRUNCATE the user's recoverable deploy state. Re-check
	// the on-disk file and abort with a `charly migrate` hint instead — the bytes stay on disk
	// for the migration to recover.
	recheck := failsafeRead
	if recheck == nil {
		recheck = func() (*DeployConfig, error) { return LoadDeployConfig(ctx) }
	}
	// Marshal the per-entry node-form bodies BEFORE the locked section: they are a pure function
	// of dc, and the lock must span only the read-modify-write of the file.
	names := make([]string, 0, len(dc.Deploy))
	for n := range dc.Deploy {
		names = append(names, n)
	}
	sort.Strings(names)
	bodies := make([]*yaml.Node, len(names))
	for i, name := range names {
		node := dc.Deploy[name]
		body, merr := marshalNode(name, &node)
		if merr != nil {
			return fmt.Errorf("marshaling deploy %q: %w", name, merr)
		}
		bodies[i] = body
	}
	// Write a unified node-form per-host charly.yml: `provides:` stays a document directive; each
	// deploy entry is a name-first node `<name>: {<disc>: <body>, <child-nodes>}` — the SAME
	// shape the node-form loader accepts (the only authoring surface), produced by the caller's
	// marshalNode callback.
	//
	// The per-host charly.yml is the SINGLE home for local system state: the deploy entries
	// (`deploy:`), the git metadata cache (`cache:`), the install ledger (`ledger:`), and the
	// local system info (`system:`). A deploy write must PRESERVE the other sections — the
	// GitClient, the ledger, and the system populator write their own sections to the same file
	// — so it updates only the provides/deploy keys of the CURRENT document, never clobbering
	// cache/ledger/system. The schema-version stamp is GONE (the schema-versioning removal
	// cutover): the file carries no schema stamp, only the authored/provides/deploy keys.
	return perhost.Apply(path, func(root *yaml.Node) (bool, error) {
		// The fail-safe re-read runs INSIDE the locked section, so the check and the write see
		// the same bytes: a config that passes here cannot have been replaced before the rename.
		onDisk, lerr := recheck()
		if lerr != nil {
			return false, fmt.Errorf("refusing to overwrite %s — the existing per-host config fails to load (%w); fix it (or remove it to regenerate) first", path, lerr)
		}
		// DEGRADED-LOAD GUARD (data-safety). The loader can DEGRADE instead of erroring: a deploy
		// entry it cannot unify comes back as an EMPTY or short DeployConfig with no error, and
		// writing dc over that state erases every entry the loader dropped. Measured on a host,
		// 2026-11-24: the overlay lost both of its deploy entries and `system:` in one run. The
		// guard compares the TYPED re-read with the file's own key count — the two things a
		// legitimate write always sees as equal — so a deliberate removal (dc smaller, file and
		// re-read agreeing) still passes, and only a load that cannot account for the file refuses.
		if onDisk != nil {
			if onFile := countDeployKeys(root); len(onDisk.Deploy) < onFile {
				return false, fmt.Errorf("refusing to write %s — it holds %d deploy entr(y|ies) but only %d load; this binary would erase the %d a degraded load dropped (fix the config first, e.g. `charly migrate`, or remove it to regenerate)", path, onFile, len(onDisk.Deploy), onFile-len(onDisk.Deploy))
			}
		}
		if dc.Provides != nil {
			pb, perr := yaml.Marshal(dc.Provides)
			if perr != nil {
				return false, fmt.Errorf("marshaling provides: %w", perr)
			}
			var pd yaml.Node
			if perr := yaml.Unmarshal(pb, &pd); perr != nil {
				return false, fmt.Errorf("re-parsing provides: %w", perr)
			}
			if len(pd.Content) == 1 {
				perhost.Set(root, pd.Content[0], "provides")
			}
		} else if so.pruneEmptyProvides {
			// A nil value REMOVES the key (perhost.Set's documented contract). The root handed
			// to this mutation is the MAPPING itself, not a document node — a document-node
			// traversal here would find nothing and silently keep the stale section.
			perhost.Set(root, nil, "provides")
		}
		// Replace the deploy entries: remove every existing deploy key, then add the new ones.
		// The deploy keys are the top-level deploy entries (isDeployEntry): reserved directives,
		// local-state sections and `volume` nodes stay in place.
		removeDeployKeys(root)
		for i, name := range names {
			root.Content = append(root.Content, kit.ScalarNode(name), bodies[i])
		}
		return true, nil
	})
}

// reservedDeployKeys are the top-level keys that are NOT deploy entries: the reserved #NodeDoc
// directives — read from the contract's ONE list (spec.DocDirectives), so a directive the schema
// adds or retires (`default:`, `section:`, the retired `defaults:`) can never disagree with this
// writer — plus `sidecar` and the legacy `version` stamp, which a per-host file may still carry.
var reservedDeployKeys = func() map[string]bool {
	m := map[string]bool{"version": true, "sidecar": true}
	for _, d := range spec.DocDirectives {
		m[d] = true
	}
	return m
}()

// isDeployEntry reports whether a top-level key of a per-host config root is a deploy entry: not a
// reserved directive or local-state section, and a value that carries a substrate kind
// (nodeFormBody, the test LoadDeployFile reads entries by). A node of any other kind — a `volume`
// node (DESIGN D-VOL-2, D-DOC-4) — is no deploy entry, so the writer neither counts nor removes it.
func isDeployEntry(key, value *yaml.Node) bool {
	if reservedDeployKeys[key.Value] {
		return false
	}
	_, _, ok := nodeFormBody(*value)
	return ok
}

// countDeployKeys counts the deploy entries in a per-host config root — the same basis
// removeDeployKeys uses, so the guard and the writer can never disagree about what a deploy key is.
func countDeployKeys(m *yaml.Node) int {
	n := 0
	for i := 0; i+1 < len(m.Content); i += 2 {
		if isDeployEntry(m.Content[i], m.Content[i+1]) {
			n++
		}
	}
	return n
}

// removeDeployKeys removes every top-level deploy entry, so the new deploy set replaces the old one;
// directives, local-state sections and nodes of other kinds stay where they are.
func removeDeployKeys(m *yaml.Node) {
	out := m.Content[:0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if isDeployEntry(m.Content[i], m.Content[i+1]) {
			continue // drop this deploy key + its value
		}
		out = append(out, m.Content[i], m.Content[i+1])
	}
	m.Content = out
}

// LoadDeployConfigForRead loads charly.yml for read-only consumption. Unlike the historical
// `dc, _ := LoadDeployConfig()` pattern (silently discards validation errors → caller proceeds
// with nil → feature degrades invisibly), this helper SURFACES the load error as a stderr
// warning while still returning nil — preserving the existing caller nil-check contract but
// giving the operator visibility into why a command behaved as if charly.yml were absent.
//
// label is a short human-readable diagnostic included in the warning message so the operator can
// trace which code path noticed the problem (e.g. "charly status", "config injectEnvProvides").
// ctx carries the invocation's RunEnv (a bed's deploy-config path).
func LoadDeployConfigForRead(label string, ctx context.Context) *DeployConfig {
	dc, err := LoadDeployConfig(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %s: charly.yml unavailable for read: %v\n", label, err)
	}
	// NEVER return nil — a caller dereferences `dc.Deploy[...]` directly (and some assign into
	// it), so an absent config (LoadDeployConfig → (nil, nil)) or a load error both degrade to
	// an EMPTY config with a live map (image-label-driven behavior), not a nil-deref /
	// nil-map-assignment panic.
	if dc == nil {
		return &DeployConfig{Deploy: map[string]DeployNode{}}
	}
	if dc.Deploy == nil {
		dc.Deploy = map[string]DeployNode{}
	}
	return dc
}

// LoadDeployConfigForWrite loads charly.yml for mutation. Unlike the historical
// `dc, _ := LoadDeployConfig()` pattern (silently discards validation errors → writer constructs
// an empty config → SaveDeployConfig truncates the file), this helper PROPAGATES the load error
// so writers can ABORT instead of destroying data.
//
// label is a short human-readable diagnostic included in the error message (e.g.
// "saveDeployState"). ctx carries the invocation's RunEnv. Returns (nil, error) when the file
// exists but failed parse/validation; (fresh empty config, nil) when the file doesn't exist;
// (parsed config, nil) on clean load.
func LoadDeployConfigForWrite(label string, ctx context.Context) (*DeployConfig, error) {
	dc, err := LoadDeployConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: refusing to write — charly.yml load failed: %w", label, err)
	}
	if dc == nil {
		dc = &DeployConfig{Deploy: make(map[string]DeployNode)}
	}
	if dc.Deploy == nil {
		dc.Deploy = make(map[string]DeployNode)
	}
	return dc, nil
}

// MergeDeployOntoMetadata applies a per-host charly.yml entry's overrides (ports, env,
// security, tunnel, secrets, …) onto label-derived image metadata. Field-level replace
// semantics.
//
// The overlay entry is keyed by deployName — the charly.yml key base the caller is operating
// on (the bed / instance / Pattern-B name), NOT meta.Image (the baked ai.opencharly.box
// short-name). For a plain deploy the two coincide, but a kind:check bed or a Pattern-B deploy
// carries a key distinct from its image, so the caller MUST pass its own deploy key (typically
// c.Image). Keying off meta.Image would read whichever sibling deploy merely shares the image
// and clobber this entry's explicit port:/env:/security:.
//
//nolint:gocyclo // field-by-field conditional overlay merge; every branch is a peer
func MergeDeployOntoMetadata(meta *spec.BoxMetadata, dc *DeployConfig, deployName, instance string) {
	// Volume isolation runs UNCONDITIONALLY (independent of any charly.yml overlay), so every
	// distinctly-named deploy gets its own volume namespace on the very first `charly config` and
	// every run after — see ScopeVolumesToDeployKey.
	ScopeVolumesToDeployKey(meta, deployName, instance)

	if dc == nil || dc.Deploy == nil || meta == nil {
		return
	}

	overlay, ok := dc.Deploy[DeployKey(deployName, instance)]
	if !ok {
		return
	}

	if overlay.Description != "" {
		// A deploy overlay's description is purely informational — it carries no status signal
		// (the maturity rung lives on the candy `status:` field and is baked into the image's
		// ai.opencharly.status label). Keep the baked meta.Status; only refresh the human-facing
		// summary.
		meta.Info = DescriptionInfo(overlay.Description)
	}
	if overlay.Tunnel != nil {
		meta.Tunnel = overlay.Tunnel
	}
	if overlay.DNS != "" {
		meta.DNS = overlay.DNS
	}
	if overlay.Env != nil {
		meta.Env = kit.EnvMapToPairs(overlay.Env)
	}
	if overlay.Security != nil {
		// Field-level merge: overlay fields override, unset fields fall through to the label-provided
		// values. A full struct replace would wipe candy defaults like shm_size when a user sets just
		// --memory-max via `charly config`.
		if overlay.Security.Privileged {
			meta.Security.Privileged = true
		}
		if len(overlay.Security.CapAdd) > 0 {
			meta.Security.CapAdd = overlay.Security.CapAdd
		}
		if len(overlay.Security.Devices) > 0 {
			meta.Security.Devices = overlay.Security.Devices
		}
		if len(overlay.Security.SecurityOpt) > 0 {
			meta.Security.SecurityOpt = overlay.Security.SecurityOpt
		}
		if overlay.Security.ShmSize != "" {
			meta.Security.ShmSize = overlay.Security.ShmSize
		}
		if overlay.Security.IpcMode != "" {
			meta.Security.IpcMode = overlay.Security.IpcMode
		}
		if overlay.Security.CgroupNS != "" {
			meta.Security.CgroupNS = overlay.Security.CgroupNS
		}
		if len(overlay.Security.GroupAdd) > 0 {
			meta.Security.GroupAdd = overlay.Security.GroupAdd
		}
		if len(overlay.Security.Mounts) > 0 {
			meta.Security.Mounts = overlay.Security.Mounts
		}
		if overlay.Security.MemoryMax != "" {
			meta.Security.MemoryMax = overlay.Security.MemoryMax
		}
		if overlay.Security.MemoryHigh != "" {
			meta.Security.MemoryHigh = overlay.Security.MemoryHigh
		}
		if overlay.Security.MemorySwapMax != "" {
			meta.Security.MemorySwapMax = overlay.Security.MemorySwapMax
		}
		if overlay.Security.Cpus != "" {
			meta.Security.Cpus = overlay.Security.Cpus
		}
	}
	// The deployment's own resolved need — its authored `need:` plus the tree-position needs
	// D-NEST-7 derives (DeriveNestedParentNeeds) — is part of the stack union the grant reads
	// (D-CAP-6, D-HW-1): the image label carries the box and its candies, and the deploy entry
	// carries the deployment.
	meta.Need = unionNeed(meta.Need, overlay.Need)
	if overlay.Network != "" {
		meta.Network = overlay.Network
	}
	if overlay.Engine != "" {
		meta.Engine = string(overlay.Engine)
	}
	// Merge charly.yml secrets onto image label secrets
	if overlay.Secret != nil {
		deployByName := make(map[string]spec.DeploySecret, len(overlay.Secret))
		for _, ds := range overlay.Secret {
			deployByName[ds.Name] = ds
		}
		// Override matching secrets from image labels with charly.yml source config
		for i, ls := range meta.Secret {
			if _, ok := deployByName[ls.Name]; ok {
				// Deploy.yml provides this secret — keep the label entry (the source override is
				// used at provisioning time, not in the label)
				_ = i
			}
		}
		// Add deploy-only secrets that aren't in the image labels
		for _, ds := range overlay.Secret {
			found := false
			for _, ls := range meta.Secret {
				if ls.Name == ds.Name {
					found = true
					break
				}
			}
			if !found {
				meta.Secret = append(meta.Secret, spec.LabelSecretEntry{
					Name:   ds.Name,
					Target: "/run/secrets/" + ds.Name,
				})
			}
		}
	}
}

// ExportAllBox exports all runtime-relevant fields for all enabled boxes in a RESOLVED project
// envelope. It reads the spec.ResolvedProject envelope, so the deploy state model is built from the
// SAME envelope inspect/list/validate consume -- no core *Config dependency. The box-authored
// deploy-overlay surfaces (description / env / env_file / security / network) ride
// #ResolvedBoxView. The box overlay carries no `version:`.
func ExportAllBox(rp *spec.ResolvedProject) *DeployConfig {
	dc := &DeployConfig{Deploy: make(map[string]DeployNode)}
	if rp == nil {
		return dc
	}
	// Deterministic name order (map iteration is random); matches the ResolvedProject.BuildTargets
	// order.
	names := make([]string, 0, len(rp.Boxes))
	for name := range rp.Boxes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		view := rp.Boxes[name]
		// Schema v4: Tunnel / DNS / Engine are not sourced from BoxConfig (they are
		// deploy-only). `acme_email` was retired from the contract entirely
		// (opencharly/spec#379) — it is neither a box nor a deploy field any more.
		entry := DeployNode{
			Description: view.Description,
			Env:         view.Env,
			EnvFile:     view.EnvFile,
			Security:    view.Security,
			Network:     view.Network,
		}
		// Only include if at least one field is set. Ports are not a box field -- they are
		// inherited from candies and auto-allocated at deploy.
		if entry.Description != "" ||
			entry.Env != nil ||
			entry.EnvFile != "" || entry.Security != nil || entry.Network != "" {
			dc.Deploy[name] = entry
		}
	}
	return dc
}

// substrateNodeOrder is the substrate EDGE discriminators a node-form deploy entry can carry, in
// PRECEDENCE order. One ordered list, not a set: an entry that (wrongly) carries two of them must
// resolve to the same kind on every run, and ranging a map would make that read nondeterministic.
var substrateNodeOrder = []string{"pod", "vm", "kubernetes", "local", "group"}

// LoadDeployFile reads a charly.yml from an arbitrary path into a DeployConfig.
//
// TWO shapes are accepted, because both exist and the import verb must not disagree with the rest
// of charly about which one is "the" file:
//
//   - the WRAPPED shape (`deploy: {<name>: <body>}`), which DeployConfig marshals to;
//   - the NAME-FIRST shape (`<name>: {pod: …}` beside the reserved document directives and per-host
//     sections — reservedDeployKeys, the ONE set the per-host writer also uses), which is what
//     ~/.config/charly/charly.yml and every project charly.yml actually contain.
//
// It returns an ERROR when the file contributes no deploy entry at all: a verb that reports an
// import it did not perform is data loss (sdk#517 — `charly deploy import` printed
// "Imported 1 file(s)" and the entry was simply absent).
func LoadDeployFile(path string) (*DeployConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var dc DeployConfig
	if err := yaml.Unmarshal(data, &dc); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if len(dc.Deploy) > 0 {
		// A wrapped entry whose body is the name-first shape (`pod: {…}`) decodes to an empty
		// flat node above; it is read again through the one entry reader so no content is dropped.
		var wrapped struct {
			Deploy map[string]yaml.Node `yaml:"deploy"`
		}
		if err := yaml.Unmarshal(data, &wrapped); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
		for name, node := range wrapped.Deploy {
			dn, ok, err := readNodeFormEntry(node)
			if err != nil {
				return nil, fmt.Errorf("parsing %s: entry %q: %w", path, name, err)
			}
			if ok {
				dc.Deploy[name] = dn
			}
		}
		return &dc, nil
	}

	// Name-first fallback: the document's top-level keys are the deploy names, and each entry's
	// body sits under its EDGE kind (`pod:`/`vm:`/…), which no flat struct field matches.
	var top map[string]yaml.Node
	if err := yaml.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	deploy := make(map[string]DeployNode, len(top))
	for name, node := range top {
		// The writer's own reserved set, so the reader and writer can never disagree about what a
		// deploy key is. A wrapped `deploy:` reaching this fallback is empty, and nodeFormBody
		// skips it as it skips any value that carries no substrate key.
		if reservedDeployKeys[name] {
			continue
		}
		dn, ok, err := readNodeFormEntry(node)
		if err != nil {
			return nil, fmt.Errorf("parsing %s: entry %q: %w", path, name, err)
		}
		if !ok {
			continue
		}
		deploy[name] = dn
	}
	if len(deploy) == 0 {
		return nil, fmt.Errorf("%s: no deploy entry found — expected a name-first entry "+
			"`<name>: {pod: …}` or the wrapped form `deploy: {<name>: …}`", path)
	}
	dc.Deploy = deploy
	return &dc, nil
}

// readNodeFormEntry is the ONE reader of a deploy entry whose body sits under its edge kind
// (`pod: {…}`), for the name-first file and for a wrapped `deploy:` entry alike. ok is false when
// the value carries no substrate key, i.e. it is not a node-form entry. Target is loader-derived
// in the unified path; a file-level read supplies it from the edge kind so a non-pod entry cannot
// be dispatched as pod by ClassifyTarget's default.
func readNodeFormEntry(node yaml.Node) (dn DeployNode, ok bool, err error) {
	body, kind, ok := nodeFormBody(node)
	if !ok {
		return DeployNode{}, false, nil
	}
	if err := body.Decode(&dn); err != nil {
		return DeployNode{}, false, err
	}
	if dn.Target == "" {
		dn.Target = kind
	}
	return dn, true, nil
}

// nodeFormBody unwraps one name-first entry to its substrate body and the edge kind that carried
// it. ok is false when the value carries no substrate key, i.e. it is not a deploy entry.
func nodeFormBody(node yaml.Node) (body yaml.Node, kind string, ok bool) {
	var inner map[string]yaml.Node
	if err := node.Decode(&inner); err != nil {
		return yaml.Node{}, "", false
	}
	// DETERMINISTIC precedence, not map order: an entry that (wrongly) carries two substrate
	// keys must resolve to the same kind on every run, so the loader cannot hand back a `vm`
	// body on one run and a `pod` body on the next. substrateNodeOrder is that precedence.
	for _, k := range substrateNodeOrder {
		if node, ok := inner[k]; ok {
			return node, k, true
		}
	}
	return yaml.Node{}, "", false
}

// RemoveBoxDeploy removes an image's entry from a deploy config.
func RemoveBoxDeploy(dc *DeployConfig, boxName string) {
	if dc != nil && dc.Deploy != nil {
		delete(dc.Deploy, boxName)
	}
}

// ensure strings is used (DescriptionInfo / ScopeVolumesToDeployKey / IsSameBaseBox are in
// deploy_state.go but the package shares the import set — strings is referenced here only by
// kit.ScalarNode-free paths; keep the explicit reference for goimports clarity).
var _ = strings.TrimSpace
