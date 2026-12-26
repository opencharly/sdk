// Package storekit is charly's one store of cached items, and names the directories charly keeps things in.
//
// The store is an OCI image layout below the cache root (D-STORE-3). Every item is one entry: an image manifest whose
// layers are the files and whose config blob is the record, the key and every time (D-STORE-6). An item that is an image
// has its own manifest and config, so it has no record: the name it was built as and the time are in an entry
// beside it. A blob is a file
// named by its digest, so content that two entries have is there once. Writers replace the index in one step and take
// turns; readers take no lock, except for a second look at a damaged or lost file.
//
// Three things below the cache root are neither in the store nor views of it: what is still being written, below
// StagingRoot, the state of the BuildKit daemon that `buildkitdrive` starts, and the lock files of running builds.
//
// A program that needs real files gets a view: hard links to the blobs, in a directory beside the store. A view
// takes no space of its own, and deleting it loses nothing.
//
// The directories come from `github.com/opencharly/spec/storeroot`, which core reads too, so every part of charly
// has the same ones (D-STORE-1).
package storekit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/opencharly/spec/storeroot"
)

// Root names one of the roots — a RE-EXPORT of the contract module's type, not a second
// declaration, so a `storekit.Root` value IS a `storeroot.Root` value and the two can never
// drift into different root sets.
type Root = storeroot.Root

const (
	// RootConfig — `$XDG_CONFIG_HOME/charly`: what the USER sets.
	RootConfig = storeroot.RootConfig
	// RootData — `$XDG_DATA_HOME/charly`: durable user data that cannot be re-derived.
	RootData = storeroot.RootData
	// RootCache — `$XDG_CACHE_HOME/charly`: everything content-addressed and re-derivable.
	// The single `CHARLY_CACHE_DIR` override relocates this one and therefore the store.
	RootCache = storeroot.RootCache
	// RootState — `$XDG_STATE_HOME/charly`: durable state that is NOT cache — install
	// ledgers, process locks, anything a restart must not lose and a `cache clear` must not
	// touch.
	RootState = storeroot.RootState
	// RootRuntime — `$XDG_RUNTIME_DIR/charly`: per-boot runtime state.
	RootRuntime = storeroot.RootRuntime
)

// Dir resolves one of the roots. It is THE resolver — no caller builds a `.cache` path by
// hand — and it resolves through the contract module (`spec/storeroot`), so the host and every
// plugin get the same answer from the same code.
func Dir(r Root) (string, error) { return storeroot.Dir(r) }

// Base resolves the unsuffixed XDG base a root lives under (for another application's directory).
func Base(r Root) (string, error) { return storeroot.Base(r) }

// BaseDirs returns the raw search path for a root that has one (configuration or data).
func BaseDirs(r Root) ([]string, error) { return storeroot.BaseDirs(r) }

// Dirs returns the root search path with charly's own tree first (configuration or data).
func Dirs(r Root) ([]string, error) { return storeroot.Dirs(r) }

// Search finds a relative file across the root's search path.
func Search(r Root, rel string) (string, bool, error) { return storeroot.Search(r, rel) }

// CacheDir resolves the cache root: `$XDG_CACHE_HOME/charly`, or `CHARLY_CACHE_DIR` when set.
// The store and its views live under it.
func CacheDir() (string, error) { return storeroot.CacheDir() }

// DataDir resolves the durable data root (`$XDG_DATA_HOME/charly`).
func DataDir() (string, error) { return storeroot.DataDir() }

// storeDirName is the directory of the store below the cache root.
const storeDirName = "store"

// CacheSubdir returns a directory of the cache root that stands beside the store: the views of one kind, or what is
// still being written. Its name is a single path element.
func CacheSubdir(name string) (string, error) {
	if name == "" || strings.ContainsRune(name, filepath.Separator) || name == "." || name == ".." {
		return "", fmt.Errorf("invalid name %q of a cache directory", name)
	}
	root, err := CacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, name), nil
}

// stagingDirName is the directory below the cache root for what is still being written.
const stagingDirName = "staging"

// StagingRoot returns the directory transient staging lives in, below the cache root, and creates it. Staging that can be large — a flattened disk, an image archive, a
// builder's output or its tarball — goes here, on the cache root's disk-backed filesystem, and
// never in $TMPDIR, which is commonly a RAM-backed tmpfs with a per-user quota shared by every
// process of the user. A caller creates its own entry with os.MkdirTemp or os.CreateTemp inside
// the returned directory and removes it when done; anything a crash leaves behind is cache,
// which `charly clean` may evict.
func StagingRoot() (string, error) {
	dir, err := CacheSubdir(stagingDirName)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating the staging directory %s: %w", dir, err)
	}
	return dir, nil
}
