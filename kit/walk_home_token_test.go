package kit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestWalkPlans_SubstitutesVenueNames: a machine is asked for its own user's names when the plan
// runs, and the file, its link and what undoes it all get them (D-SCH-7).
func TestWalkPlans_SubstitutesVenueNames(t *testing.T) {
	candyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(candyDir, "marker.txt"), []byte("MARKER\n"), 0o644); err != nil {
		t.Fatalf("seed candy file: %v", err)
	}
	exec := newFakeExec() // its RunCapture answers for the user u
	plans := []spec.InstallPlanView{{
		Steps: []spec.InstallStepView{{
			Kind:      "File",
			Scope:     spec.ScopeUser,
			CandyName: "c",
			CandyDir:  candyDir,
			Dest:      "${HOME}/probe/copied.txt",
			FileEntry: &spec.File{Copy: "marker.txt", Mode: "0644"},
		}},
	}}
	if _, err := WalkPlans(context.Background(), exec, plans, WalkOpts{}); err != nil {
		t.Fatalf("WalkPlans: %v", err)
	}
	const want = "/home/u/probe/copied.txt"
	if _, ok := exec.puts[want]; !ok {
		t.Errorf("copy did not land at the resolved home path %q; PutFile saw %v", want, keysOf(exec.puts))
	}
	for path := range exec.puts {
		if strings.Contains(path, "$") {
			t.Errorf("PutFile destination still names a variable: %q", path)
		}
	}
}

// TestWalkPlans_ExplicitHomeOptWins — a caller that already knows the venue home must not
// trigger a probe, and its value must be the one substituted.
func TestWalkPlans_ExplicitHomeOptWins(t *testing.T) {
	candyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(candyDir, "m"), []byte("x"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	exec := newFakeExec()
	plans := []spec.InstallPlanView{{
		Steps: []spec.InstallStepView{{
			Kind: "File", Scope: spec.ScopeUser, CandyName: "c", CandyDir: candyDir,
			Dest: "${HOME}/m", FileEntry: &spec.File{Copy: "m"},
		}},
	}}
	if _, err := WalkPlans(context.Background(), exec, plans, WalkOpts{Home: "/srv/app"}); err != nil {
		t.Fatalf("WalkPlans: %v", err)
	}
	if _, ok := exec.puts["/srv/app/m"]; !ok {
		t.Errorf("explicit WalkOpts.Home not honoured; PutFile saw %v", keysOf(exec.puts))
	}
}

// TestStepCarriesHomeToken covers the lazy-probe predicate across every field family, so
// a future field addition that forgets one is caught here rather than in a venue.
func TestStepCarriesHomeToken(t *testing.T) {
	tok := spec.HomeToken
	carrying := map[string]spec.InstallStepView{
		"ExtractDest": {ExtractDest: tok + "/x"},
		"UnitPath":    {UnitPath: tok + "/x"},
		"UnitText":    {UnitText: "ExecStart=" + tok + "/bin/a"},
		"Snippet":     {Snippet: "export P=" + tok},
		"Destination": {Destination: tok + "/x"},
		"EnvVars":     {EnvVars: map[string]string{"P": tok + "/bin"}},
		"PathAdd":     {PathAdd: []string{tok + "/bin"}},
		"PathAppend":  {PathAppend: []string{tok + "/bin"}},
	}
	for name, step := range carrying {
		s := step
		if !stepCarriesHomeToken(&s) {
			t.Errorf("%s: token not detected", name)
		}
		resolveStepHome(&s, "/home/u")
		if stepCarriesHomeToken(&s) {
			t.Errorf("%s: token survived resolution", name)
		}
	}
	// A step with no token must not trigger a probe.
	plain := spec.InstallStepView{Dest: "/etc/x", UnitText: "[Unit]"}
	if stepCarriesHomeToken(&plain) {
		t.Error("a token-free step must not report as carrying one")
	}
}

// TestResolveStepHomeNoopOnEmptyHome — an unresolvable home must leave the view untouched
// rather than substituting an empty string and producing a bare "/probe/..." path.
func TestResolveStepHomeNoopOnEmptyHome(t *testing.T) {
	s := spec.InstallStepView{UnitPath: spec.HomeToken + "/probe"}
	resolveStepHome(&s, "")
	if s.UnitPath != spec.HomeToken+"/probe" {
		t.Errorf("empty home must be a no-op, got %q", s.UnitPath)
	}
}
