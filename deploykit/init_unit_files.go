package deploykit

import (
	"fmt"
	"os"
	"strings"
)

// defaultUnsatisfiedInitDepends is the reporter installed at process start: the stderr
// printer. It is kept separately so SetUnsatisfiedInitDependsReporter(nil) can RESTORE it
// rather than leave whatever a caller swapped in — the documented contract that the first
// cut of this seam stated but did not implement (sdk#520 review).
var defaultUnsatisfiedInitDepends = func(boxName, initName, dependsCandy string) {
	fmt.Fprintf(os.Stderr, "warning: %s\n", UnsatisfiedInitDependsMessage(boxName, initName, dependsCandy))
}

// UnsatisfiedInitDependsMessage is the ONE text of the "init depends_candy missing" warning,
// without its trailing newline. The default reporter prints it as `warning: <text>`; a
// consumer that must also put the warning into its OWN diagnostics (plugin-box's
// `box validate` summary — sdk#519/#521) calls THIS instead of restating the prose, so the
// two surfaces cannot drift.
//
// It names the INIT, never `depends_candy` for the runtime: the vocabulary spells that field
// as a bare name or a pinned remote ref, and only the init's own name is the binary the image
// will look for in $PATH.
func UnsatisfiedInitDependsMessage(boxName, initName, dependsCandy string) string {
	return fmt.Sprintf(
		"box %q resolves init %q, which depends on the %q candy, but that candy is not in "+
			"this project's scanned set — the fetch that should have materialized it did not, so "+
			"nothing was injected: the image will declare init %q with no %s implementation installed "+
			"and fail at start. Check that the init vocabulary's depends_candy ref exists and is "+
			"reachable.",
		boxName, initName, dependsCandy, initName, initName)
}

var unsatisfiedInitDepends = defaultUnsatisfiedInitDepends

// SetUnsatisfiedInitDependsReporter replaces the reporter above and returns the previous
// one, so a caller that must COUNT this warning can observe it instead of only printing
// it. Without that seam `charly box validate` printed the warning and then summarised
// `0 warnings, 0 errors` — the detection writes to stderr, a side channel the validator's
// tally cannot see, so the zero-warnings landing rule was blind to it (sdk#519).
//
// A nil argument RESTORES the default stderr printer and returns the reporter that was
// installed before the call, so a caller can always put back what it found:
// `prev := Set(fn); defer Set(prev)`.
func SetUnsatisfiedInitDependsReporter(f func(boxName, initName, dependsCandy string)) func(boxName, initName, dependsCandy string) {
	prev := unsatisfiedInitDepends
	if f == nil {
		unsatisfiedInitDepends = defaultUnsatisfiedInitDepends
		return prev
	}
	unsatisfiedInitDepends = f
	return prev
}

// orderSatisfiesInitDepends reports whether a box's RESOLVED candy order already
// supplies the init's depends_candy.
//
// A candy at the root of a repository has the name of the repository, not of its
// entity, so `@github.com/opencharly/layer-supervisord`
// scans as "layer-supervisord" while the entity it defines — and the one the init's
// `depends_candy: supervisord` names — is "supervisord". The org wraps entities in
// `<kind>-<entity>` repos (layer-, pod-, plugin-), so the wrapper prefix is the
// convention, not an accident.
//
// Matching the bare name, the last path segment, and that segment's `-<entity>` suffix
// covers every shape in the corpus without pretending the scanned name is the entity
// name. Where it still cannot tell — a repo whose name shares no token with its entity
// — the caller reports rather than guesses, which is the honest outcome.
func orderSatisfiesInitDepends(order []string, dependsCandy string) bool {
	if dependsCandy == "" {
		return false
	}
	for _, key := range order {
		if key == dependsCandy {
			return true
		}
		seg := key
		if i := strings.LastIndex(seg, "/"); i != -1 {
			seg = seg[i+1:]
		}
		if seg == dependsCandy || strings.HasSuffix(seg, "-"+dependsCandy) {
			return true
		}
	}
	return false
}
