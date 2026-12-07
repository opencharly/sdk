package sdk

import (
	"context"
	"runtime/debug"
	"testing"

	pb "github.com/opencharly/spec/proto"
)

// TestDescribeVersionDerived proves the wire Calver is DERIVED, not a literal: a builder-injected
// PluginVersion reaches Describe verbatim, and with none injected the answer is an honest value
// from the build info (never empty, never a hand-kept date).
func TestDescribeVersionDerived(t *testing.T) {
	old := PluginVersion
	defer func() { PluginVersion = old }()

	PluginVersion = "v0.2026341.414"
	srv := NewMeta([]ProvidedCapability{{Class: "verb", Word: "x", InputDef: "#Input"}}, testSchemaFS())
	caps, err := srv.Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if got := caps.GetCalver(); got != "v0.2026341.414" {
		t.Fatalf("Describe Calver = %q, want the injected PluginVersion", got)
	}

	PluginVersion = ""
	caps, err = NewMeta([]ProvidedCapability{{Class: "verb", Word: "x", InputDef: "#Input"}}, testSchemaFS()).Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if got := caps.GetCalver(); got != "(devel)" {
		t.Fatalf("Describe Calver = %q, want the honest (devel) fallback with no injection and no module named", got)
	}
}

// TestVersionExport covers the exported derivation a custom meta uses.
func TestVersionExport(t *testing.T) {
	old := PluginVersion
	defer func() { PluginVersion = old }()
	PluginVersion = "vTEST-export"
	if got := Version(); got != "vTEST-export" {
		t.Fatalf("Version() = %q, want the injected vTEST-export", got)
	}
	PluginVersion = ""
	if got := Version(); got != "(devel)" {
		t.Fatalf("Version() = %q, want the honest (devel) with no injection", got)
	}
}

// TestFromModuleDerivesDependencyVersion proves the compiled-in path: a plugin that names its
// own module through FromModule reports that module's build-info version. The EXPECTED value is
// read here from the test binary's build info directly (not through the code under test), so
// deleting moduleVersion or the FromModule branch makes Describe fall back to "(devel)" and the
// assertion fails. When the test binary records no version for the module (a workspace build),
// the instrument cannot observe the branch and the test skips visibly.
func TestFromModuleDerivesDependencyVersion(t *testing.T) {
	old := PluginVersion
	defer func() { PluginVersion = old }()
	PluginVersion = ""

	const dep = "github.com/opencharly/spec"
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		t.Skip("the test binary records no build info")
	}
	var want string
	for _, d := range bi.Deps {
		if d.Path == dep {
			want = d.Version
			if d.Replace != nil {
				want = d.Replace.Version
			}
		}
	}
	if want == "" || want == "(devel)" {
		t.Skipf("the test binary records no version for %s", dep)
	}

	caps, err := NewMeta([]ProvidedCapability{{Class: "verb", Word: "x", InputDef: "#Input"}}, testSchemaFS(), FromModule(dep)).
		Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if got := caps.GetCalver(); got != want {
		t.Fatalf("Describe Calver = %q, want the %s build-info version %q", got, dep, want)
	}
}
