package sdk

import (
	"context"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/protobuf/proto"
)

// BuildCapabilities with no requires must be byte-identical to the pre-change shape:
// the wire Capabilities.requires field stays empty, so a plugin with no dependencies
// is unaffected (the 145 sdk.NewMeta( call sites across the corpus are unchanged).
func TestBuildCapabilitiesNoRequiresIsEmpty(t *testing.T) {
	caps, err := BuildCapabilities("2026.176.0001", []ProvidedCapability{{Class: "verb", Word: "x", InputDef: "#Input"}}, testSchemaFS(), "schema")
	if err != nil {
		t.Fatal(err)
	}
	if got := caps.GetRequires(); len(got) != 0 {
		t.Fatalf("requires = %v, want empty for a nil-requires plugin", got)
	}
}

// A declared Requirement travels onto the wire Capabilities.requires field, carrying
// class/word/source/optional — the host resolves each before treating the plugin as
// loaded. Marshalled + round-tripped, so the field is proven on the wire, not merely
// in-memory.
func TestBuildCapabilitiesRequiresRoundTrip(t *testing.T) {
	caps, err := BuildCapabilitiesWithRequires("2026.176.0001",
		[]ProvidedCapability{{Class: "verb", Word: "x", InputDef: "#Input"}},
		[]Requirement{
			{Class: "verb", Word: "enc"},
			{Class: "kind", Word: "sidecar", Source: "github.com/opencharly/plugin-sidecar/candy/plugin-sidecar", Optional: true},
		}, testSchemaFS(), "schema")
	if err != nil {
		t.Fatal(err)
	}
	wire, err := proto.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	var got pb.Capabilities
	if err := proto.Unmarshal(wire, &got); err != nil {
		t.Fatal(err)
	}
	reqs := got.GetRequires()
	if len(reqs) != 2 {
		t.Fatalf("requires length = %d, want 2", len(reqs))
	}
	if reqs[0].GetClass() != "verb" || reqs[0].GetWord() != "enc" || reqs[0].GetSource() != "" || reqs[0].GetOptional() {
		t.Errorf("requirement[0] = %+v, want {verb enc \"\" false}", reqs[0])
	}
	if reqs[1].GetClass() != "kind" || reqs[1].GetWord() != "sidecar" ||
		reqs[1].GetSource() != "github.com/opencharly/plugin-sidecar/candy/plugin-sidecar" || !reqs[1].GetOptional() {
		t.Errorf("requirement[1] = %+v, want {kind sidecar <ref> true}", reqs[1])
	}
}

// NewMetaWithRequires must wire its declared requirements through fixedMeta.Describe —
// the authoring entry point a plugin actually uses. This test fails if the
// fixedMeta.requires field or the Describe wiring were dropped (the BuildCapabilities
// tests above would still pass, so this exercises the branch they do not).
func TestNewMetaWithRequiresDescribeCarriesRequires(t *testing.T) {
	srv := NewMetaWithRequires(
		[]ProvidedCapability{{Class: "verb", Word: "x", InputDef: "#Input"}},
		[]Requirement{{Class: "verb", Word: "enc"}},
		testSchemaFS())
	caps, err := srv.Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	reqs := caps.GetRequires()
	if len(reqs) != 1 {
		t.Fatalf("Describe requires length = %d, want 1 (fixedMeta.requires not wired?)", len(reqs))
	}
	if reqs[0].GetClass() != "verb" || reqs[0].GetWord() != "enc" {
		t.Errorf("requirement = %+v, want {verb enc}", reqs[0])
	}
}

// NewMeta (no requires) must Describe with an empty requires — the unchanged path the
// existing 145 sdk.NewMeta( call sites rely on.
func TestNewMetaDescribeHasNoRequires(t *testing.T) {
	srv := NewMeta([]ProvidedCapability{{Class: "verb", Word: "x", InputDef: "#Input"}}, testSchemaFS())
	caps, err := srv.Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if got := caps.GetRequires(); len(got) != 0 {
		t.Fatalf("Describe requires = %v, want empty", got)
	}
}

// A subcommand capability's command_parent is part of its IDENTITY and must travel on
// the wire ProvidedCapability, so an out-of-process plugin nests exactly like a
// compiled-in one. This fails without the field (the pre-change ProvidedCapability had
// no command_parent and BuildCapabilities dropped it).
func TestBuildCapabilitiesCommandParentRoundTrip(t *testing.T) {
	caps, err := BuildCapabilities("2026.176.0001",
		[]ProvidedCapability{
			{Class: "subcommand", Word: "generate", CommandParent: "box", InputDef: "#Input"},
			{Class: "subcommand", Word: "feature", InputDef: "#Input"},
		}, testSchemaFS(), "schema")
	if err != nil {
		t.Fatal(err)
	}
	wire, err := proto.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	var got pb.Capabilities
	if err := proto.Unmarshal(wire, &got); err != nil {
		t.Fatal(err)
	}
	provided := got.GetProvided()
	if len(provided) != 2 {
		t.Fatalf("provided length = %d, want 2", len(provided))
	}
	if provided[0].GetCommandParent() != "box" {
		t.Errorf("provided[0].CommandParent = %q, want %q", provided[0].GetCommandParent(), "box")
	}
	if provided[1].GetCommandParent() != "" {
		t.Errorf("provided[1].CommandParent = %q, want empty (top-level)", provided[1].GetCommandParent())
	}
}

// A command_parent outside class=subcommand is a declaration error, caught at serve time
// so the host never sees an off-grammar identity (only subcommands nest).
func TestBuildCapabilitiesRejectsCommandParentOffSubcommand(t *testing.T) {
	_, err := BuildCapabilities("2026.176.0001",
		[]ProvidedCapability{{Class: "verb", Word: "x", CommandParent: "box", InputDef: "#Input"}}, testSchemaFS(), "schema")
	if err == nil {
		t.Fatal("BuildCapabilities accepted a command parent on a non-subcommand capability")
	}
}

// A requirement may name a NESTED subcommand peer distinctly from its top-level twin; the
// parent rides the wire PluginRequirement.command_parent field.
func TestBuildCapabilitiesRequirementCommandParentRoundTrip(t *testing.T) {
	caps, err := BuildCapabilitiesWithRequires("2026.176.0001",
		[]ProvidedCapability{{Class: "verb", Word: "x", InputDef: "#Input"}},
		[]Requirement{
			{Class: "subcommand", Word: "feature"},
			{Class: "subcommand", Word: "feature", CommandParent: "box"},
		}, testSchemaFS(), "schema")
	if err != nil {
		t.Fatal(err)
	}
	wire, err := proto.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	var got pb.Capabilities
	if err := proto.Unmarshal(wire, &got); err != nil {
		t.Fatal(err)
	}
	reqs := got.GetRequires()
	if len(reqs) != 2 {
		t.Fatalf("requires length = %d, want 2", len(reqs))
	}
	if reqs[0].GetCommandParent() != "" {
		t.Errorf("requires[0].CommandParent = %q, want empty (top-level)", reqs[0].GetCommandParent())
	}
	if reqs[1].GetCommandParent() != "box" {
		t.Errorf("requires[1].CommandParent = %q, want %q", reqs[1].GetCommandParent(), "box")
	}
}

// A kind's `contents` declaration (it serves ops.OpContent) must travel on the wire
// ProvidedCapability: the host publishes exactly the declaring kinds as content_kinds, so a dropped
// flag makes a content kind silently never asked — an image built without its skills.
func TestBuildCapabilitiesContentsRoundTrip(t *testing.T) {
	caps, err := BuildCapabilities("2026.176.0001",
		[]ProvidedCapability{
			{Class: "kind", Word: "skill", InputDef: "#Input", Contents: true},
			{Class: "kind", Word: "hook", InputDef: "#Input"},
		}, testSchemaFS(), "schema")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range caps.GetProvided() {
		got[c.GetWord()] = c.GetContents()
	}
	if !got["skill"] || got["hook"] {
		t.Fatalf("contents on the wire = %v, want skill=true hook=false", got)
	}
}

// A CommandModel travels only on a subcommand capability (DESIGN D-ROLE-6): accepted there,
// refused on every other class.
func TestBuildCapabilitiesCommandModelRoundTripOnSubcommand(t *testing.T) {
	model := &spec.CLIModel{Name: "box", Leaves: []spec.CLILeaf{{Path: "box validate"}}}
	caps, err := BuildCapabilities("2026.176.0001",
		[]ProvidedCapability{{Class: "subcommand", Word: "validate", CommandParent: "box", CommandModel: model}},
		testSchemaFS(), "schema")
	if err != nil {
		t.Fatalf("BuildCapabilities rejected a subcommand CommandModel: %v", err)
	}
	if got := caps.GetProvided(); len(got) != 1 || !strings.Contains(string(got[0].GetCommandModelJson()), `"name":"box"`) {
		t.Fatalf("provided = %+v, want one capability carrying the CommandModel JSON", got)
	}
}

func TestBuildCapabilitiesRejectsCommandModelOffSubcommand(t *testing.T) {
	model := &spec.CLIModel{Name: "box", Leaves: []spec.CLILeaf{{Path: "box validate"}}}
	_, err := BuildCapabilities("2026.176.0001",
		[]ProvidedCapability{{Class: "verb", Word: "x", CommandModel: model}},
		testSchemaFS(), "schema")
	if err == nil {
		t.Fatal("BuildCapabilities accepted a CommandModel on a non-subcommand capability")
	}
}
