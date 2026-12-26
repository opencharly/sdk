package loaderkit

// load_cache.go keeps the merged tree of a loaded project in the one store (D-STORE-3), because several processes of
// one charly run load the same project, and merging it through CUE takes long.
//
// The key is a digest of all inputs (D-LAW-7): the walk's envelope, which has the content of every document and every
// repository the load reached and the digest of the binary's own vocabulary, the version of `spec`, which owns the
// schema, and that of `sdk`, which owns the merge. An entry does not expire: other inputs make another key.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

// mediaTypeMergedTree is the media type of a merged tree in the store.
const mediaTypeMergedTree = "application/vnd.opencharly.merged.v1+json"

// mergeWait bounds the wait for another process that merges the same project.
const mergeWait = 30 * time.Minute

// mergedTreeKey is the key of a project's merged tree.
func mergedTreeKey(lp *spec.LoadedProject) (string, error) {
	envelope, err := digestOf(lp)
	if err != nil {
		return "", fmt.Errorf("encode the loaded project: %w", err)
	}
	inputs := schemaLoaderComponents()
	inputs["envelope"] = envelope
	key, err := digestOf(inputs)
	if err != nil {
		return "", err
	}
	return "merged/project@sha256:" + key, nil
}

// digestOf is the SHA-256 of a value's JSON, in which the keys of a map are sorted.
func digestOf(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// schemaLoaderComponents is the ONE computation of the (schema, loader) identity pair
// (R3): the compiled spec module version keys the CUE schema, the sdk module version
// keys the loader/reshape logic. Both the key of a merged tree
// (mergedTreeKey) and the derived-view path (reshapeViewIdentityFn) derive from
// THIS map, so the two can never disagree on what a schema/loader change is.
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
// module versions and prove mergedTreeKey re-keys on a schema/loader change.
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

// MaterializeLoadedProjectCached fills merged from the store, or calls materialize and stores what it made. Like
// materialize it registers merged under the project's id. Processes that load the same project at the same time merge
// it once. A store that cannot be used is an error; a damaged entry is made again.
func MaterializeLoadedProjectCached(lp *spec.LoadedProject, merged *spec.UnifiedFile, byID map[int64]*spec.UnifiedFile, materialize func(lp *spec.LoadedProject, merged *spec.UnifiedFile, byID map[int64]*spec.UnifiedFile) error) error {
	key, err := mergedTreeKey(lp)
	if err != nil {
		return err
	}
	store, err := storekit.Open()
	if err != nil {
		return fmt.Errorf("the store of merged projects: %w", err)
	}
	stored := func() bool {
		if !readMergedTree(store, key, merged) {
			return false
		}
		if lp.ID != 0 {
			byID[lp.ID] = merged
		}
		return true
	}
	if stored() {
		return nil
	}
	release, err := storekit.LockKey(key, mergeWait)
	if err != nil {
		return fmt.Errorf("wait for another load of the project: %w", err)
	}
	defer func() { _ = release() }()
	if stored() {
		return nil
	}
	if err := materialize(lp, merged, byID); err != nil {
		return err
	}
	tree, err := MarshalMaterialized(merged)
	if err != nil {
		return fmt.Errorf("encode the merged project: %w", err)
	}
	dgst, err := store.PutBlob(tree)
	if err != nil {
		return fmt.Errorf("store the merged project: %w", err)
	}
	if _, err := store.PutEntry(storekit.Entry{Key: key, MediaType: mediaTypeMergedTree, Payload: dgst}); err != nil {
		return fmt.Errorf("store the merged project: %w", err)
	}
	return nil
}

// readMergedTree fills merged from the store. It answers false for what is not there or is damaged.
func readMergedTree(store *storekit.Store, key string, merged *spec.UnifiedFile) bool {
	entry, ok, err := store.LookupEntry(key)
	if err != nil || !ok {
		return false
	}
	tree, err := store.ReadBlob(entry.Payload)
	if err != nil {
		return false
	}
	var read spec.UnifiedFile
	if UnmarshalMaterialized(tree, &read) != nil {
		return false
	}
	*merged = read
	return true
}
