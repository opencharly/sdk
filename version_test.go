package sdk

import (
	"context"
	"testing"

	pb "github.com/opencharly/spec/proto"
)

// TestDescribeVersionDerived proves the wire Calver is DERIVED, not a literal: a builder-injected
// PluginVersion reaches Describe verbatim, and with none injected the answer is an honest value
// from the build info (here, the test binary's own — never empty, never a hand-kept date).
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
	if got := caps.GetCalver(); got == "" || got == "v0.2026341.414" {
		t.Fatalf("Describe Calver = %q, want a derived value (not empty, not the previous injection)", got)
	}
}
