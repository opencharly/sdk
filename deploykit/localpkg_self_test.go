package deploykit

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/proc/reexectest"
	"github.com/opencharly/spec/spec"
)

// With no build context, a process that never registered as the charly CLI — this test binary —
// has no build under test and executes nothing: run as `version` or `generate-packages`, it would
// re-run the suite, which reaches this call again and recurses without bound.
func TestGenerateLocalPkg_UnregisteredDefaultExecutesNothing(t *testing.T) {
	read := reexectest.Log(t)
	s := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: testPacLocalPkgDef()}
	for _, build := range []*spec.LocalPkgBuildContext{nil, {CalVer: "2026.339.0900", PluginsDir: t.TempDir()}} {
		if _, err := generateLocalPkg(context.Background(), s, build, false); err == nil || !strings.Contains(err.Error(), "not a registered charly CLI") {
			t.Fatalf("build %+v: err = %v, want the not-registered refusal", build, err)
		}
	}
	if got := read(); got != "" {
		t.Fatalf("the test binary was executed with %q", got)
	}
}

// A registered charly CLI is the default build under test: it packages itself, at its registered
// build, through its own generate-packages.
func TestGenerateLocalPkg_RegisteredDefaultIsTheRunningCLI(t *testing.T) {
	read := reexectest.Log(t)
	t.Cleanup(proc.RegisterCharlyCLI("2026.339.0900"))
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: testPacLocalPkgDef()}
	_, _ = generateLocalPkg(context.Background(), s, &spec.LocalPkgBuildContext{PluginsDir: t.TempDir()}, false)
	got := read()
	if strings.Count(got, "\n") != 0 || !strings.HasPrefix(got, "generate-packages ") ||
		!strings.Contains(got, "--binary "+self+" ") || !strings.Contains(got, "--version 2026.339.0900 ") {
		t.Fatalf("executions = %q, want one `generate-packages --binary %s … --version 2026.339.0900`", got, self)
	}
}
