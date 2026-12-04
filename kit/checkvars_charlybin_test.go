package kit

import (
	"errors"
	"testing"
)

// Host-side runtime plans must invoke the binary that started the check/deploy-verify
// run. In particular, they must not fall back to a potentially stale `charly` found on
// PATH (the R10 local-command failure this guards). StampCharlyBin /
// NewRuntimeCheckVarResolver stamp CHARLY_BIN with the active executable so a plan step
// referencing ${CHARLY_BIN} re-enters through the active binary. Relocated from charly's
// checkrun_charlybin_test.go (CHECK-cone move) alongside the functions themselves.
func TestRuntimeCheckVarResolver_UsesActiveCharlyBinary(t *testing.T) {
	orig := CurrentCharlyExecutable
	t.Cleanup(func() { CurrentCharlyExecutable = orig })
	CurrentCharlyExecutable = func() (string, error) { return "/worktree/bin/charly", nil }

	r := NewRuntimeCheckVarResolver(map[string]string{"IMAGE": "test"})
	if got := r.Env["CHARLY_BIN"]; got != "/worktree/bin/charly" {
		t.Fatalf("CHARLY_BIN = %q, want active worktree binary", got)
	}
	if !r.HasRuntime {
		t.Fatal("runtime resolver lost runtime state")
	}
}

// CHARLY_BIN is deliberately never synthesized from PATH: an unavailable active
// executable leaves the variable unresolved rather than silently selecting an
// unrelated installed charly.
func TestRuntimeCheckVarResolver_DoesNotFallBackToPath(t *testing.T) {
	orig := CurrentCharlyExecutable
	t.Cleanup(func() { CurrentCharlyExecutable = orig })
	CurrentCharlyExecutable = func() (string, error) { return "", errors.New("unavailable") }

	r := NewRuntimeCheckVarResolver(nil)
	if _, ok := r.Env["CHARLY_BIN"]; ok {
		t.Fatal("CHARLY_BIN must remain unresolved when the active executable is unavailable")
	}
}

// StampCharlyBin is nil-safe and idempotent — the kit.ResolveCheckVarsRuntime call sites
// wrap their result through it.
func TestStampCharlyBin_NilSafe(t *testing.T) {
	if got := StampCharlyBin(nil); got != nil {
		t.Fatalf("StampCharlyBin(nil) = %v, want nil", got)
	}
}

// fakeCharly points the active executable at path and its `version` at the given answer,
// restoring both afterwards. Each test uses its own path, since the stamp memoizes per path.
func fakeCharly(t *testing.T, path, version string, err error) *int {
	t.Helper()
	origExe, origVer := CurrentCharlyExecutable, CharlyVersionOf
	t.Cleanup(func() { CurrentCharlyExecutable, CharlyVersionOf = origExe, origVer })
	calls := 0
	CurrentCharlyExecutable = func() (string, error) { return path, nil }
	CharlyVersionOf = func(p string) (string, error) {
		calls++
		if p != path {
			t.Fatalf("CharlyVersionOf(%q), want the active executable %q", p, path)
		}
		return version, err
	}
	return &calls
}

// A check asserts that an installed charly IS the build under test by comparing it with
// ${CHARLY_VERSION}, so the resolver carries the active executable's own build.
func TestRuntimeCheckVarResolver_StampsActiveCharlyVersion(t *testing.T) {
	fakeCharly(t, "/worktree/bin/charly-version-stamp", "2026.338.1542", nil)

	r := NewRuntimeCheckVarResolver(nil)
	if got := r.Env["CHARLY_VERSION"]; got != "2026.338.1542" {
		t.Fatalf("CHARLY_VERSION = %q, want the active executable's build 2026.338.1542", got)
	}
}

// A `version` that fails leaves CHARLY_VERSION unresolved — never an empty string a
// comparison could match, never a version read from another charly.
func TestRuntimeCheckVarResolver_VersionUnresolvedWhenVersionFails(t *testing.T) {
	fakeCharly(t, "/worktree/bin/charly-version-fails", "", errors.New("exit status 1"))

	r := NewRuntimeCheckVarResolver(nil)
	if v, ok := r.Env["CHARLY_VERSION"]; ok {
		t.Fatalf("CHARLY_VERSION = %q, want it unresolved when `version` fails", v)
	}
	if r.Env["CHARLY_BIN"] != "/worktree/bin/charly-version-fails" {
		t.Fatalf("CHARLY_BIN = %q, want the active executable even when its version fails", r.Env["CHARLY_BIN"])
	}
}

// The build is read once per executable: a run builds a resolver per step, and the active
// executable does not change underneath it.
func TestStampCharlyBin_VersionReadOncePerExecutable(t *testing.T) {
	calls := fakeCharly(t, "/worktree/bin/charly-version-once", "2026.338.1600", nil)

	for range 3 {
		if got := NewRuntimeCheckVarResolver(nil).Env["CHARLY_VERSION"]; got != "2026.338.1600" {
			t.Fatalf("CHARLY_VERSION = %q, want 2026.338.1600", got)
		}
	}
	if *calls != 1 {
		t.Fatalf("CharlyVersionOf called %d times, want 1", *calls)
	}
}
