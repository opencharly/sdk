package loaderkit

// load_cache.go — the host-side MATERIALIZED-TREE cache (the 32-lane oversubscription stall
// root fix, SIGQUIT goroutine dumps 2026-09-05).
//
// ROOT. Every "charly deploy add" / "charly check live" / rebuild phase spawns a CLI
// subcommand child that RE-MATERIALIZES the full merged deploy tree through CUE:
// ResolveMergedDeployTreeViaExecutor → MaterializeLoadedProject → the CUE disjunction unify over
// the project's pinned-repo tree (goroutine 1 [runnable] inside
// cuelang.org/go/cue/.../doDisjunct/crossProduct/processDisjunctions). Under 32-lane
// oversubscription every lane's child burns CPU in the unify, the unify exceeds its budget, and
// the parent's os/exec.Cmd.Run (host_build_cli.go via executorReverseServer.HostBuild) waits
// forever. The unify's OUTPUT — the merged spec.UnifiedFile — is a DETERMINISTIC function of the
// walk envelope (spec.LoadedProject) plus the embedding binary's compiled schema/registry, so the
// wave's later children can reuse the first child's materialization instead of re-running the
// unify.
//
// HOOK. The cache wraps the MaterializeLoadedProject SEAM inside LoadSeamsFromExecutor
// (load_executor.go) — the ONE seam constructor BOTH loader placements drive loaderkit.LoadUnified
// through (the compiled-in host placement, hostLoaderExecutor — the CLI subcommand child's own
// load — and every genuine out-of-process plugin over Executor.HostBuild). One change point covers
// every consumer, and the shared on-disk Store under the charly cache dir is what lets the wave's
// separate OS processes reuse ONE another's work.
//
// STORAGE. The mechanism is the ONE shared spec/cache ArtifactStore (R3): an OCI
// Image Layout (oci-layout + index.json + blobs/<alg>/<digest>) — lock-free
// atomic reads, a per-key flock + double-check on the miss path (Fill), and
// Docker-style prune by entry cap. This file OWNS only the materialize-specific
// inputs — the KEY (the components digest) and the tree wire codec.
//
// KEY (the project config state + the resolved refs' hashes, content-addressed). The key is the
// components digest of three inputs: (1) the walk envelope's SHA-256 — the FULL materialize input:
// root config, directive import:/repo: pins, flat imports, discovered manifests and every mounted
// namespace, i.e. the CONTENT of every ref the walk resolved (fetched pinned repos are walked into
// the envelope, CanonicalRef → EnsureRepoDownloaded → parsed docs/manifests), and the host's
// embedded default vocabulary digest (LoadedProject.EmbeddedDefaultsDigest — the vocabulary the
// materialize step merges is an input too, so a binary whose embedded charly.yml changed re-keys);
// (2) the compiled
// SCHEMA identity — the spec module version that owns schema/*.cue (the former schema CalVer
// component is GONE with the schema-versioning removal cutover; the CUE schema now lives wholly in
// the spec module, so a schema change ships in a new spec version); (3) the compiled LOADER logic
// identity (the sdk module version — loaderkit's parse/fold changes ship in a new sdk version). Any
// config change, ref re-pin, branch advance, fetched-content change, schema change, or loader-logic
// change re-keys.
//
// The entry RECORDS the components too, so the read refuses an entry whose components differ from
// the current ones (self-detection). There is NO time validity (the Docker cache rule): an old entry
// whose components match is served; reclamation of stale-input orphans is the Store prune's
// storage-only job.
//
// Freshness is content, not VCS state: a local replace target under development carries uncommitted
// edits, so hashing the tree CONTENT (the envelope carries every resolved ref's bytes) catches a
// bump where a git-HEAD-keyed stamp would serve a stale binary. The sdk + spec contract modules
// resolve from the proxy at pinned require versions, which the envelope's content hash covers.

import (
	"encoding/json"
	"fmt"
	"runtime/debug"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/cache"
	"github.com/opencharly/spec/spec"
)

// materializedCacheDir returns the materialized-tree cache root: the directory `materialized`
// below the cache root (D-STORE-1 — `$XDG_CACHE_HOME/charly`, or `CHARLY_CACHE_DIR` when set, resolved by
// `spec/storeroot` through `sdk/storekit`).
//
// There is no SECOND override here (`CHARLY_MATERIALIZED_CACHE` does not exist): a per-cache variable
// would be a second resolver, and D-STORE-1 admits exactly one.
func materializedCacheDir() (string, error) {
	return storekit.CacheSubdir("materialized")
}

var (
	// materializedCacheMaxEntries bounds the cache SIZE (the Docker builder --keep-storage
	// analogue): the Store's write path opportunistically reclaims the oldest entries beyond the
	// cap. Reclamation is STORAGE-bound only — validity is purely component-based (valid while the
	// charly.yml content + schema + loader identity are unchanged; ANY change re-materializes and a
	// new entry is written automatically — no manual invalidation, no time expiry — the Docker
	// cache rule).
	materializedCacheMaxEntries = 32
	// materializedTreeCacheEnabled is the escape hatch + test hook: when false every load
	// materializes directly, exactly as before the cache existed. Tests flip it to demonstrate the
	// no-cache behavior (the materializer is called once per load).
	materializedTreeCacheEnabled = true
)

// materializedStore opens the shared Store for the materialized tree (the ONE cache mechanism).
// A cache root that cannot be resolved is an error, never an inert store: a load that silently
// caches nothing hides a misconfigured host (D-LAW-5).
func materializedStore() (*cache.Layout, error) {
	dir, err := materializedCacheDir()
	if err != nil {
		return nil, fmt.Errorf("materialized-tree cache: %w", err)
	}
	layout, err := cache.OpenLayoutLimited(dir, materializedCacheMaxEntries)
	if err != nil {
		return nil, fmt.Errorf("materialized-tree cache: %w", err)
	}
	return layout, nil
}

// loadedProjectCacheKey derives the Store key (the components digest) AND the components
// themselves (the same three values, recorded in the entry for the read-time drift check). An
// error (an un-marshalable envelope) means the cache cannot participate — callers fall back to a
// direct materialize.
func loadedProjectCacheKey(lp *spec.LoadedProject) (string, map[string]string, error) {
	env, err := json.Marshal(lp)
	if err != nil {
		return "", nil, fmt.Errorf("materialized-tree cache key: encode walk envelope: %w", err)
	}
	comps := schemaLoaderComponents()
	comps["config_hash"] = cache.HashHex(string(env))
	return cache.KeyDigest(comps), comps, nil
}

// schemaLoaderComponents is the ONE computation of the (schema, loader) identity pair
// (R3): the compiled spec module version keys the CUE schema, the sdk module version
// keys the loader/reshape logic. Both the materialized-tree Store key
// (loadedProjectCacheKey) and the derived-view path (reshapeViewIdentityFn) derive from
// THIS map, so the two cache layers can never disagree on what a schema/loader change is.
func schemaLoaderComponents() map[string]string {
	return map[string]string{
		"schema_identity": moduleIdentity(specModulePath),
		"loader_identity": moduleIdentity(sdkModulePath),
	}
}

// moduleIdentity names a dependency module's compiled version from the build info, so a change to
// code the schema/loader logic lives in re-keys the cache. Fallback (no build info, e.g. go test):
// "bare" so tests in one binary share one namespace.
func moduleIdentity(path string) string {
	return moduleIdentityFn(path)
}

// moduleIdentityFn is a package var (not a func literal inline) so tests inject DIFFERENT
// module versions and prove loadedProjectCacheKey re-keys on a schema/loader change.
var moduleIdentityFn = func(path string) string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info == nil {
		return "bare"
	}
	for _, m := range info.Deps {
		if m.Path == path {
			return path + "@" + m.Version
		}
	}
	return "bare"
}

// sdkModulePath is loaderkit's own module path — the identity key is the module that OWNS this
// file's logic (any rename here must rename this constant with it).
const sdkModulePath = "github.com/opencharly/sdk"

// specModulePath is the module that owns schema/*.cue (the former schema-CalVer cache component):
// the CUE schema lives wholly in the spec contract module, so a schema change ships as a new spec
// version.
const specModulePath = "github.com/opencharly/spec"

// MaterializeLoadedProjectCached wraps the registry-coupled materialize leg with the host-side
// materialized-tree cache: same-state loads reuse the stored merged tree instead of re-running the
// CUE unify. It is the cache's seam-shaped face, wired by LoadSeamsFromExecutor around
// loader-executor MaterializeLoadedProject legs (compiled-in host AND out-of-process executor) —
// see the file header for the root + design. materialize must have the LoaderExecutor
// contract's semantics: fill merged (and the byID registration) from lp.
//
// Failure contract: an unresolvable cache root (materializedCacheDir) is returned to the caller
// — the host cannot address its cache and the load fails loud (D-LAW-5), never on an inert store.
// A key error, a corrupt entry, or a marshal failure still degrades to materialize(lp, merged,
// byID) exactly as if the cache did not exist, and a hit that fails to decode is re-materialized.
// Store-INTERNAL failures (a lock timeout, an IO error) never reach here: Store.Fill degrades them
// to computing the value directly, so the only other error Fill returns is the materialize
// callback's own — which is the real load error and is propagated.
func MaterializeLoadedProjectCached(lp *spec.LoadedProject, merged *spec.UnifiedFile, byID map[int64]*spec.UnifiedFile, materialize func(lp *spec.LoadedProject, merged *spec.UnifiedFile, byID map[int64]*spec.UnifiedFile) error) error {
	if !materializedTreeCacheEnabled || lp == nil {
		// Disabled cache → every load materializes directly, exactly as before the cache
		// existed. A nil envelope would key to a bogus "null" entry — also degrade to direct
		// (a nil lp panics in the real seam anyway, so nothing here can be cached).
		return materialize(lp, merged, byID)
	}
	key, comps, kerr := loadedProjectCacheKey(lp)
	if kerr != nil {
		return materialize(lp, merged, byID)
	}
	// materialized records whether the miss path filled `merged` directly (the original,
	// no-round-trip semantics): the callback materializes straight into the caller's `merged`
	// under the Store's per-key lock, so a cold load pays NO extra marshal/unmarshal, and a hit
	// decodes the stored tree.
	materialized := false
	store, serr := materializedStore()
	if serr != nil {
		return serr
	}
	e, ferr := store.Fill(key, func() (cache.Entry, error) {
		if err := materialize(lp, merged, byID); err != nil {
			return cache.Entry{}, err
		}
		materialized = true
		tree, merr := MarshalMaterialized(merged)
		if merr != nil {
			// A marshal failure is not a load failure: return an empty entry (the Store stores
			// it, but the len check below re-materializes each load) so the caller keeps the
			// directly-materialized `merged`.
			return cache.Entry{}, nil
		}
		return cache.Entry{Payload: tree, Components: comps}, nil
	})
	if ferr != nil {
		return ferr
	}
	if materialized {
		return nil
	}
	if err := UnmarshalMaterialized(e.Payload, merged); err != nil {
		// An empty (marshal-degrade) or corrupt entry: re-materialize directly.
		return materialize(lp, merged, byID)
	}
	// Reproduce MaterializeLoadedProject's first step — registering THIS project's merged tree
	// under its walk-assigned id — so a caller that keeps byID observes the same pointer
	// registration a real materialize would perform.
	if lp.ID != 0 {
		byID[lp.ID] = merged
	}
	return nil
}
