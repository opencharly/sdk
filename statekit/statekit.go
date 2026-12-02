// Package statekit is the ONE store for a deployment's realized state (DESIGN.md D-DEP-5): "resolved
// ports and images, bindings, leases, reverse records, the kind's own records — lives in the state root
// (§20), written through `put` with a `state` key". It is what the host's `get`/`put`/`state_commit`
// (§4.6, opencharly/spec#483) serve for the `state` row of the store table, and what core writes a
// `bind` handle into (D-CAP-4).
//
// THE CONTRACT IS NOT DEFINED HERE. spec.StateKey, spec.StateCommitInput, spec.StateRecord and
// spec.Digest are generated from opencharly/spec's schema/store.cue (the DESIGN.cue:1415-1454 port);
// this package owns only the WRITE PATH — where a record lives, that a commit replaces a deployment's
// records together, and that a stale commit is refused.
//
// THE ROWS THAT SHAPE THIS CODE:
//
//   - #StateKey {identity, name}: one record per (deployment, name), stored as
//     <dir>/<identity>/<name>.json. A record's value is the calling kind's own shape (#Opaque, S10):
//     the store never inspects it.
//   - P3, "a revision is a digest, not a node": a deployment's REVISION is the digest of its committed
//     record set (name → value), so it needs no counter and no extra field, and two stores holding the
//     same records agree on it.
//   - #StateCommitInput {identity, revision, record}: "the transaction `put` cannot be" — the
//     deployment's WHOLE record set is replaced by `record`, atomically, and only when `revision` is
//     the revision the store holds. A stale revision is ErrStaleRevision, never a partial write.
//
// WHERE THE RECORDS LIVE: under the STATE root, resolved by the ONE resolver
// (storekit.Dir(storekit.RootState), the contract's storeroot) — never by hand-building an XDG path.
// Open takes the directory so a test injects its own root (D-STORE-8); OpenDefault resolves the real
// one.
//
// THE LOCK: every read-modify-write of one deployment's records serializes on that deployment's file
// lock (spec/lock, the contract's one advisory-lock primitive — the same auditkit uses), so two
// processes cannot interleave a put and a commit. This is the STORE's serialization; the command-wide
// deployment lock of D-DEP-4 is core's and sits above it.
package statekit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"
)

const (
	recordDirMode  = 0o700
	recordFileMode = 0o600
	recordExt      = ".json"
	lockWait       = 30 * time.Second
)

var (
	// ErrNotFound reports a #StateKey with no committed record.
	ErrNotFound = errors.New("state: no such record")
	// ErrStaleRevision reports a commit whose revision is not the store's current one (D-DEP-4).
	ErrStaleRevision = errors.New("state: stale revision")
	// ErrInvalidKey reports a key or record the store cannot name: an empty identity or name, or one
	// that is not a plain path segment.
	ErrInvalidKey = errors.New("state: invalid key")
)

// Store holds the realized state of every deployment under one directory.
type Store struct {
	dir string
}

// Open returns a Store over dir, creating it when absent. Pass an injected directory in a test
// (D-STORE-8); use OpenDefault in production.
func Open(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("%w: the state directory is empty", ErrInvalidKey)
	}
	if err := os.MkdirAll(dir, recordDirMode); err != nil {
		return nil, fmt.Errorf("state: create %s: %w", dir, err)
	}
	return &Store{dir: dir}, nil
}

// OpenDefault returns the Store over the deployments directory of the STATE root (D-DEP-5).
func OpenDefault() (*Store, error) {
	root, err := storekit.Dir(storekit.RootState)
	if err != nil {
		return nil, fmt.Errorf("state: resolve the state root: %w", err)
	}
	return Open(filepath.Join(root, "deployments"))
}

// Dir is the directory this Store holds.
func (s *Store) Dir() string { return s.dir }

// Get returns the record key names, or ErrNotFound.
func (s *Store) Get(key spec.StateKey) (spec.Opaque, error) {
	if err := checkKey(key.Identity, key.Name); err != nil {
		return nil, err
	}
	release, err := s.lock(key.Identity)
	if err != nil {
		return nil, err
	}
	defer func() { _ = release() }()
	return s.read(key.Identity, key.Name)
}

// Put writes one record and returns the digest of its value (#PutOutput).
func (s *Store) Put(key spec.StateKey, value spec.Opaque) (spec.Digest, error) {
	if err := checkKey(key.Identity, key.Name); err != nil {
		return "", err
	}
	release, err := s.lock(key.Identity)
	if err != nil {
		return "", err
	}
	defer func() { _ = release() }()
	dir := s.identityDir(key.Identity)
	if err := os.MkdirAll(dir, recordDirMode); err != nil {
		return "", fmt.Errorf("state: create %s: %w", dir, err)
	}
	if err := writeRecord(dir, key.Name, value); err != nil {
		return "", err
	}
	return Digest(value)
}

// Revision returns the digest of identity's committed record set (P3). A deployment with no records
// has the revision of the empty set, so a first commit names it like any other.
func (s *Store) Revision(identity spec.Ref) (spec.Digest, error) {
	if err := checkKey(identity, "revision"); err != nil {
		return "", err
	}
	release, err := s.lock(identity)
	if err != nil {
		return "", err
	}
	defer func() { _ = release() }()
	return s.revision(identity)
}

// Commit replaces identity's whole record set with in.Record, atomically, when in.Revision is the
// store's current revision; otherwise it returns ErrStaleRevision and writes nothing.
func (s *Store) Commit(in spec.StateCommitInput) error {
	if err := checkKey(in.Identity, "revision"); err != nil {
		return err
	}
	seen := map[spec.Name]bool{}
	for _, r := range in.Record {
		if err := checkKey(in.Identity, r.Name); err != nil {
			return err
		}
		if seen[r.Name] {
			return fmt.Errorf("%w: record %q appears twice in one commit", ErrInvalidKey, r.Name)
		}
		seen[r.Name] = true
	}
	release, err := s.lock(in.Identity)
	if err != nil {
		return err
	}
	defer func() { _ = release() }()
	current, err := s.revision(in.Identity)
	if err != nil {
		return err
	}
	if in.Revision != current {
		return fmt.Errorf("%w: %s holds %s, the commit names %s", ErrStaleRevision, in.Identity, current, in.Revision)
	}
	// Stage the new set beside the live one, then swap the directories: a reader sees the old set or
	// the new one, never a mix.
	live := s.identityDir(in.Identity)
	staged, err := os.MkdirTemp(s.dir, ".commit-*")
	if err != nil {
		return fmt.Errorf("state: stage the commit: %w", err)
	}
	defer func() { _ = os.RemoveAll(staged) }()
	for _, r := range in.Record {
		if err := writeRecord(staged, r.Name, r.Value); err != nil {
			return err
		}
	}
	retired := staged + ".old"
	if err := os.Rename(live, retired); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("state: retire the live records of %s: %w", in.Identity, err)
	}
	if err := os.Rename(staged, live); err != nil {
		_ = os.Rename(retired, live)
		return fmt.Errorf("state: install the committed records of %s: %w", in.Identity, err)
	}
	_ = os.RemoveAll(retired)
	return nil
}

// Digest is the digest of a value as the store records it: sha256 over its JSON encoding, whose map
// keys encoding/json writes sorted, so equal values have equal digests.
func Digest(value any) (spec.Digest, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("state: encode the value: %w", err)
	}
	sum := sha256.Sum256(b)
	return spec.Digest("sha256:" + hex.EncodeToString(sum[:])), nil
}

func (s *Store) identityDir(identity spec.Ref) string { return filepath.Join(s.dir, string(identity)) }

func (s *Store) lock(identity spec.Ref) (func() error, error) {
	release, err := lock.AcquireFileLockWithin(filepath.Join(s.dir, "."+string(identity)+".lock"), true, lockWait)
	if err != nil {
		return nil, fmt.Errorf("state: lock %s: %w", identity, err)
	}
	return release, nil
}

func (s *Store) read(identity spec.Ref, name spec.Name) (spec.Opaque, error) {
	b, err := os.ReadFile(filepath.Join(s.identityDir(identity), string(name)+recordExt))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s/%s", ErrNotFound, identity, name)
	}
	if err != nil {
		return nil, fmt.Errorf("state: read %s/%s: %w", identity, name, err)
	}
	var v spec.Opaque
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("state: decode %s/%s: %w", identity, name, err)
	}
	return v, nil
}

// revision is the digest of identity's record set; the caller holds the identity's lock.
func (s *Store) revision(identity spec.Ref) (spec.Digest, error) {
	entries, err := os.ReadDir(s.identityDir(identity))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("state: list %s: %w", identity, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if n := e.Name(); !e.IsDir() && strings.HasSuffix(n, recordExt) {
			names = append(names, strings.TrimSuffix(n, recordExt))
		}
	}
	sort.Strings(names)
	set := make(map[string]spec.Opaque, len(names))
	for _, n := range names {
		v, err := s.read(identity, spec.Name(n))
		if err != nil {
			return "", err
		}
		set[n] = v
	}
	return Digest(set)
}

func writeRecord(dir string, name spec.Name, value spec.Opaque) error {
	b, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("state: encode %s: %w", name, err)
	}
	tmp, err := os.CreateTemp(dir, "."+string(name)+".*")
	if err != nil {
		return fmt.Errorf("state: stage %s: %w", name, err)
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("state: write %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("state: write %s: %w", name, err)
	}
	if err := os.Chmod(tmp.Name(), recordFileMode); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("state: write %s: %w", name, err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, string(name)+recordExt)); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("state: install %s: %w", name, err)
	}
	return nil
}

// checkKey refuses a key the store cannot name as a plain directory and file: the identity and name
// are #Ref/#Name on the wire, but a Go caller can hand the store anything, so the path-safety check
// is the store's own.
func checkKey(identity spec.Ref, name spec.Name) error {
	for _, part := range []string{string(identity), string(name)} {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) || strings.HasPrefix(part, ".") {
			return fmt.Errorf("%w: %q is not a plain path segment", ErrInvalidKey, part)
		}
	}
	return nil
}
