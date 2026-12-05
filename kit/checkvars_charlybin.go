package kit

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/opencharly/spec/proc"
)

// checkvars_charlybin.go — CHARLY_BIN and CHARLY_VERSION stamping for a runtime check-var
// resolver (CHECK-cone move, extracted from charly's checkrun.go). Shared by BOTH the check
// runtime (a live baked-plan run) and the deploy runtime (the local `target: local`
// deploy's `--verify` plan run) — an R10 plan step referencing ${CHARLY_BIN} must
// drive the ACTIVE binary rather than whatever a stale PATH happens to select,
// regardless of which cone is running the plan. os.Executable() is portable to any
// process, including a compiled-in plugin candy (same binary, same process).

// CurrentCharlyExecutable is the executable that owns the current check/deploy-verify
// run. Keeping it a package var (not a direct os.Executable() call) lets a caller's test
// prove the resolver contract uses the ACTIVE binary rather than a stale PATH selection.
var CurrentCharlyExecutable = os.Executable

// CharlyVersionOf reports the build a charly executable was made from. For another executable it
// is that executable's own `version` output. For THIS process's executable it is the build the
// process registered as the charly CLI (proc.CharlyCLI), and an error when it registered none:
// the process never executes itself to ask, because only a charly CLI answers `version` with its
// build — a `go test` binary re-runs its whole suite instead, which reaches this call again and
// recurses without bound. A package var so a test proves the stamping without executing a binary.
var CharlyVersionOf = func(path string) (string, error) {
	if isOwnExecutable(path) {
		_, version, err := proc.CharlyCLI()
		return version, err
	}
	out, err := exec.Command(path, "version").Output()
	return strings.TrimSpace(string(out)), err
}

// isOwnExecutable reports whether path names this process's executable file.
func isOwnExecutable(path string) bool {
	self, err := os.Executable()
	if err != nil {
		return false
	}
	a, errA := os.Stat(self)
	b, errB := os.Stat(path)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// charlyVersions memoizes CharlyVersionOf per executable path: a run builds many resolvers,
// and the active executable's build does not change while it runs.
var charlyVersions sync.Map // path → string

// ActiveCharly reports the active charly executable and the build it was made from (its own
// `version`, memoized per path). path is "" when the executable cannot be named; err is set when
// its build cannot be read, and version is then "". Never synthesized from PATH.
func ActiveCharly() (path, version string, err error) {
	path, err = CurrentCharlyExecutable()
	if err != nil {
		return "", "", fmt.Errorf("naming the active charly executable: %w", err)
	}
	if strings.TrimSpace(path) == "" {
		return "", "", fmt.Errorf("naming the active charly executable: empty path")
	}
	if v, ok := charlyVersions.Load(path); ok {
		return path, v.(string), nil
	}
	v, err := CharlyVersionOf(path)
	if err != nil {
		return path, "", fmt.Errorf("reading the build of %s: %w", path, err)
	}
	if v == "" {
		return path, "", fmt.Errorf("reading the build of %s: empty version", path)
	}
	charlyVersions.Store(path, v)
	return path, v, nil
}

// StampCharlyBin records the active charly executable into a runtime check-var resolver's
// Env: its path as CHARLY_BIN, so host-side plan re-entry (a step referencing
// ${CHARLY_BIN}) drives the active binary instead of a stale PATH selection, and its build
// as CHARLY_VERSION, so a step can assert that an installed charly IS the build under test
// (`test "$(charly version)" = "${CHARLY_VERSION}"`). Neither is ever
// synthesized from PATH: an unavailable executable, or one whose `version` fails, leaves
// the variable unresolved instead of silently naming an unrelated installed charly.
// nil-safe; idempotent.
func StampCharlyBin(res *CheckVarResolver) *CheckVarResolver {
	if res == nil {
		return res
	}
	if res.Env == nil {
		res.Env = map[string]string{}
	}
	path, version, err := ActiveCharly()
	if path == "" {
		return res
	}
	res.Env["CHARLY_BIN"] = path
	if err == nil {
		res.Env["CHARLY_VERSION"] = version
	}
	return res
}

// NewRuntimeCheckVarResolver constructs a runtime check-var resolver (HasRuntime true)
// from an env map, stamping CHARLY_BIN and CHARLY_VERSION via StampCharlyBin.
func NewRuntimeCheckVarResolver(env map[string]string) *CheckVarResolver {
	if env == nil {
		env = map[string]string{}
	}
	return StampCharlyBin(&CheckVarResolver{Env: env, HasRuntime: true})
}
