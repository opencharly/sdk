package statekit_test

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/opencharly/sdk/statekit"
	"github.com/opencharly/spec/spec"
)

func open(t *testing.T) *statekit.Store {
	t.Helper()
	s, err := statekit.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return s
}

func TestPutThenGetRoundTrips(t *testing.T) {
	s := open(t)
	key := spec.StateKey{Identity: "comfyui", Name: "binding"}
	if _, err := s.Get(key); !errors.Is(err, statekit.ErrNotFound) {
		t.Fatalf("get before put = %v, want ErrNotFound", err)
	}
	value := spec.Opaque{"env": map[string]any{"OLLAMA_HOST": map[string]any{"provided_by": "ollama"}}}
	digest, err := s.Put(key, value)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	want, _ := statekit.Digest(value)
	if digest != want {
		t.Fatalf("put returned %s, want the digest of the value %s", digest, want)
	}
	got, err := s.Get(key)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if d, _ := statekit.Digest(got); d != want {
		t.Fatalf("get returned %v (digest %s), want the value put (digest %s)", got, d, want)
	}
}

func TestCommitReplacesTheWholeSetAndRefusesAStaleRevision(t *testing.T) {
	s := open(t)
	id := spec.Ref("comfyui")
	if _, err := s.Put(spec.StateKey{Identity: id, Name: "old"}, spec.Opaque{"a": 1.0}); err != nil {
		t.Fatalf("put: %v", err)
	}
	rev, err := s.Revision(id)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	if again, _ := s.Revision(id); again != rev {
		t.Fatalf("revision is not stable: %s then %s", rev, again)
	}

	// A stale revision is refused and writes nothing.
	stale, _ := statekit.Digest("not the current set")
	err = s.Commit(spec.StateCommitInput{Identity: id, Revision: stale, Record: []spec.StateRecord{{Name: "new", Value: map[string]any{"b": 2.0}}}})
	if !errors.Is(err, statekit.ErrStaleRevision) {
		t.Fatalf("stale commit = %v, want ErrStaleRevision", err)
	}
	if _, err := s.Get(spec.StateKey{Identity: id, Name: "new"}); !errors.Is(err, statekit.ErrNotFound) {
		t.Fatalf("a refused commit wrote a record: %v", err)
	}

	// The current revision replaces the set: "old" is gone, "new" is there, and the revision moved.
	if err := s.Commit(spec.StateCommitInput{Identity: id, Revision: rev, Record: []spec.StateRecord{{Name: "new", Value: map[string]any{"b": 2.0}}}}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if _, err := s.Get(spec.StateKey{Identity: id, Name: "old"}); !errors.Is(err, statekit.ErrNotFound) {
		t.Fatalf("a committed set kept a record it did not name: %v", err)
	}
	if _, err := s.Get(spec.StateKey{Identity: id, Name: "new"}); err != nil {
		t.Fatalf("the committed record is missing: %v", err)
	}
	if next, _ := s.Revision(id); next == rev {
		t.Fatalf("the revision did not move after a commit that changed the set (%s)", rev)
	}
}

func TestAFirstCommitNamesTheEmptySetRevision(t *testing.T) {
	s := open(t)
	rev, err := s.Revision("fresh")
	if err != nil {
		t.Fatalf("revision of an unknown deployment: %v", err)
	}
	empty, _ := statekit.Digest(map[string]spec.Opaque{})
	if rev != empty {
		t.Fatalf("an unknown deployment's revision = %s, want the empty set's %s", rev, empty)
	}
	if err := s.Commit(spec.StateCommitInput{Identity: "fresh", Revision: rev, Record: []spec.StateRecord{{Name: "binding", Value: map[string]any{}}}}); err != nil {
		t.Fatalf("first commit: %v", err)
	}
}

// TestConcurrentCommitsOnOneRevisionAdmitExactlyOne proves the store serializes commits: N writers
// that all read the same revision race to commit, and exactly one wins; the rest see ErrStaleRevision.
func TestConcurrentCommitsOnOneRevisionAdmitExactlyOne(t *testing.T) {
	s := open(t)
	id := spec.Ref("raced")
	rev, err := s.Revision(id)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	const writers = 8
	var wg sync.WaitGroup
	errs := make([]error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = s.Commit(spec.StateCommitInput{Identity: id, Revision: rev, Record: []spec.StateRecord{{Name: "binding", Value: map[string]any{"writer": float64(i)}}}})
		}(i)
	}
	wg.Wait()
	won, stale := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case errors.Is(err, statekit.ErrStaleRevision):
			stale++
		default:
			t.Fatalf("unexpected commit error: %v", err)
		}
	}
	if won != 1 || stale != writers-1 {
		t.Fatalf("won=%d stale=%d, want exactly one winner of %d", won, stale, writers)
	}
}

func TestKeysThatAreNotPlainSegmentsAreRefused(t *testing.T) {
	s := open(t)
	for _, key := range []spec.StateKey{
		{Identity: "", Name: "binding"},
		{Identity: "comfyui", Name: ""},
		{Identity: "..", Name: "binding"},
		{Identity: "comfyui", Name: "../escape"},
		{Identity: "a/b", Name: "binding"},
		{Identity: "comfyui", Name: ".hidden"},
	} {
		if _, err := s.Put(key, spec.Opaque{}); !errors.Is(err, statekit.ErrInvalidKey) {
			t.Errorf("put %+v = %v, want ErrInvalidKey", key, err)
		}
	}
	err := s.Commit(spec.StateCommitInput{Identity: "comfyui", Revision: "x", Record: []spec.StateRecord{{Name: "a", Value: map[string]any{}}, {Name: "a", Value: map[string]any{}}}})
	if !errors.Is(err, statekit.ErrInvalidKey) {
		t.Errorf("a commit naming one record twice = %v, want ErrInvalidKey", err)
	}
}

// TestOpenDefaultLivesUnderTheStateRoot is D-DEP-5: the production store resolves the STATE root
// through the one resolver, and holds its records in that root's deployments directory.
func TestOpenDefaultLivesUnderTheStateRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CHARLY_STATE_HOME", root)
	s, err := statekit.OpenDefault()
	if err != nil {
		t.Fatalf("open default: %v", err)
	}
	if want := filepath.Join(root, "deployments"); s.Dir() != want {
		t.Fatalf("Dir() = %s, want %s", s.Dir(), want)
	}
	if _, err := s.Put(spec.StateKey{Identity: "comfyui", Name: "binding"}, spec.Opaque{}); err != nil {
		t.Fatalf("put through the default store: %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(root, "deployments", "comfyui", "binding.json")); len(m) != 1 {
		t.Fatalf("the record is not under the state root: %v", m)
	}
}
