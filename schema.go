package sdk

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"

	"github.com/opencharly/spec/capability"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/schemacompose"
	"github.com/opencharly/spec/schemaconcat"
	"github.com/opencharly/spec/spec"
)

// ProvidedCapability is one capability a plugin serves plus the CUE def that
// validates its plugin_input — the SDK-facing form of the proto ProvidedCapability.
// An external plugin lists these in its Describe; the host validates authored
// plugin_input for each word against its def in the served schema.
//
// Relocated to spec/capability (#55 import-purity, Rule 2: the descriptor types are
// plain Go structs whose only non-stdlib reference is spec/spec, so a cuelang-free
// slice holds them — keeping cuelang confined to spec/climodel's ValidateGenerated);
// re-exported here so the 92 plugin candy call sites compile UNCHANGED. charly core
// re-points to capability.ProvidedCapability directly (the import-purity gate).
type ProvidedCapability = capability.ProvidedCapability

// CLISubcommand is one DECLARED child of a class="command" capability's own CLI word — see
// ProvidedCapability.Subcommands. Relocated to spec/climodel (#55 import-purity); re-exported
// here so candy call sites compile UNCHANGED.
type CLISubcommand = climodel.CLISubcommand

// StepContract is the SDK-facing form of the proto StepContract — a class="step" plugin's
// declared install-step Scope/Venue/Gate. Reverse is NOT declared (an external step's
// teardown ops are recorded dynamically from its OpExecute reply).
//
// The typed spec.StepContract is the single canonical form (the former string-form
// StepContract was deleted in the strict-cleanup cutover — R3); re-exported here so
// plugin candy call sites compile UNCHANGED.
type StepContract = spec.StepContract

// Requirement is one declared inter-plugin dependency an authoring plugin supplies,
// mirroring the candy `plugin.requires:` entry and the wire PluginRequirement. Class+Word
// name the peer ("<class>:<word>"); Source is the peer's candy ref for a peer outside the
// project closure (fetched declaratively instead of by a call-time ExtraRef); Optional
// makes an absent peer a recorded skip rather than a load failure. The host resolves every
// requirement against the provider registry and connects it — identically in every
// placement (compiled-in, project-declared external, demand-loaded).
type Requirement struct {
	Class    string // the peer's ProviderClass ("verb"/"kind"/...)
	Word     string // the peer's reserved word, e.g. "enc"
	Source   string // optional canonical candy ref for a peer outside the project closure
	Optional bool   // an absent peer is recorded and skipped rather than failing the load
	// CommandParent is set ONLY when the peer is a NESTED class=="command"
	// capability: its parent command word (e.g. "box") — the peer's registry
	// identity is `<command>:<Word>:<CommandParent>`, distinct from the top-level
	// `<command>:<Word>`. "" for every non-nested peer. Mirrors the same field on
	// ProvidedCapability and the three-segment `command:<word>:<parent>` manifest
	// form.
	CommandParent string
}

// BuildCapabilities is the serve-side half of the "every plugin ships its own CUE
// schema" contract. It concatenates the plugin's embedded schema/*.cue via the SAME
// schemaconcat contract charly uses for its base (R3 — one concat loop, no
// duplicate), COMPOSES it as ONE CUE module instance to fail loudly on a broken or
// empty schema (spec/schemacompose: an import of the spec module — the shape this
// contract exists for since the concat→package cutover — is refused by a text compile
// with no module in scope, at the first import clause), and assembles the Describe
// reply carrying the raw .cue source the host composes onto its base.
//
// schemaFS is the plugin's `//go:embed schema/*.cue` FS; dir is the embedded
// subdirectory ("schema"). A plugin that wants a module of its own — or that imports
// the spec schema — also embeds `cue.mod/module.cue` at the FS root, which
// schemacompose.ServedSchema picks up as the schema's own module declaration.
func BuildCapabilities(calver string, provided []ProvidedCapability, schemaFS fs.FS, dir string) (*pb.Capabilities, error) {
	return BuildCapabilitiesWithRequires(calver, provided, nil, schemaFS, dir)
}

// deployTraitsToProto projects a substrate's DECLARED #DeployTraits onto the wire message. Every
// field the host consults must cross, including the D-NEST-7 host row: it travels as CUE #Need
// JSON in host_json (the same bytes-carrier pattern as command_model_json), because a field the
// trait schema grows and this conversion omits is silently absent from the host's snapshot
// (opencharly/spec#604).
func deployTraitsToProto(t *spec.DeployTraits) (*pb.DeployTraits, error) {
	dt := &pb.DeployTraits{
		Venue:                t.Venue,
		ImageBacked:          t.ImageBacked,
		ImageContext:         t.ImageContext,
		MachineVenue:         t.MachineVenue,
		ExclusiveVenue:       t.ExclusiveVenue,
		LeafOnly:             t.LeafOnly,
		BracketedLifecycle:   t.BracketedLifecycle,
		BedTarget:            t.BedTarget,
		SupportsEphemeral:    t.SupportsEphemeral,
		SupportsFromSnapshot: t.SupportsFromSnapshot,
	}
	if t.Host != nil {
		raw, err := json.Marshal(t.Host)
		if err != nil {
			return nil, fmt.Errorf("marshal the host row: %w", err)
		}
		dt.HostJson = raw
	}
	return dt, nil
}

// BuildCapabilitiesWithRequires is BuildCapabilities plus the plugin's declared
// inter-plugin dependencies. They travel on the wire Capabilities.requires field, so
// the host can resolve + connect each peer declaratively (identical in every
// placement). A plugin with no dependencies calls BuildCapabilities, which forwards a
// nil requires — byte-identical to before.
func BuildCapabilitiesWithRequires(calver string, provided []ProvidedCapability, requires []Requirement, schemaFS fs.FS, dir string) (*pb.Capabilities, error) {
	// NO SCHEMA-LESS PLUGINS (there is no stub-gate relaxation). Every
	// plugin MUST serve a non-empty, self-contained CUE schema — its single source
	// for typed params, charly.yml/env configuration, runtime validation, and Go
	// code generation. There is no input-less exemption: a plugin whose capability
	// declares no structured input (a pass-through command, a substrate kind, a
	// deploy target) still ships its schema — the "doc schema" — so EVERY plugin
	// presents the same CUE-validated, code-generated surface with no exceptions.
	// The host gate (registerPluginUnitSchema, the charly leg of this cutover)
	// enforces the same rule, so a plugin cannot reach the wire without one.
	if schemaFS == nil {
		return nil, fmt.Errorf("plugin ships NO CUE schema: every plugin MUST serve a non-empty schema (there is no schema-less plugin)")
	}
	body, _, err := schemaconcat.ConcatSchema(schemaFS, dir, nil)
	if err != nil {
		return nil, fmt.Errorf("plugin schema: %w", err)
	}
	if strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("plugin ships an EMPTY CUE schema: every plugin MUST serve a non-empty schema")
	}
	if _, err := schemacompose.ServedSchema(nil, schemaFS, dir); err != nil {
		return nil, fmt.Errorf("plugin schema does not compile: %w", err)
	}
	out := make([]*pb.ProvidedCapability, 0, len(provided))
	for _, c := range provided {
		if c.CommandParent != "" && c.Class != "command" {
			return nil, fmt.Errorf("plugin capability %s:%s declares a command parent %q outside class=command", c.Class, c.Word, c.CommandParent)
		}
		pc := &pb.ProvidedCapability{Class: c.Class, Word: c.Word, InputDef: c.InputDef, Structural: c.Structural, Lifecycle: c.Lifecycle, Preresolve: c.Preresolve, Validates: c.Validates, Contents: c.Contents, Phase: c.Phase, Primary: c.Primary, Interactive: c.Interactive, CommandParent: c.CommandParent}
		if c.CommandModel != nil {
			if c.Class != "command" {
				return nil, fmt.Errorf("plugin capability %s:%s declares a command model outside class=command", c.Class, c.Word)
			}
			if err := ValidateGenerated("#CLIModel", c.CommandModel); err != nil {
				return nil, fmt.Errorf("plugin command model %s: %w", c.Word, err)
			}
			model, err := json.Marshal(c.CommandModel)
			if err != nil {
				return nil, fmt.Errorf("plugin command model %s: %w", c.Word, err)
			}
			pc.CommandModelJson = model
		}
		if c.StepContract != nil {
			// PluginPaths travels with the contract for the same reason Emits does: the HOST acts on
			// it (it is the flag that makes the host inject the connected plugin set into this step's
			// input), so a field dropped here is a capability the plugin declares and the host never
			// sees (opencharly/charly#1131).
			pc.StepContract = &pb.StepContract{Scope: c.StepContract.Scope.String(), Venue: int32(c.StepContract.Venue), Gate: string(c.StepContract.Gate), Emits: c.StepContract.Emits, PluginPaths: c.StepContract.PluginPaths}
		}
		for _, sc := range c.Subcommands {
			pc.Subcommands = append(pc.Subcommands, &pb.CLISubcommand{Name: sc.Name, Help: sc.Help, Hidden: sc.Hidden})
		}
		if c.DeployTraits != nil {
			dt, err := deployTraitsToProto(c.DeployTraits)
			if err != nil {
				return nil, fmt.Errorf("plugin capability %s:%s deploy traits: %w", c.Class, c.Word, err)
			}
			pc.DeployTraits = dt
		}
		out = append(out, pc)
	}
	reqs := make([]*pb.PluginRequirement, 0, len(requires))
	for _, r := range requires {
		if r.CommandParent != "" && r.Class != "command" {
			return nil, fmt.Errorf("plugin requirement %s:%s declares a command parent %q outside class=command", r.Class, r.Word, r.CommandParent)
		}
		reqs = append(reqs, &pb.PluginRequirement{
			Class:         r.Class,
			Word:          r.Word,
			Source:        r.Source,
			Optional:      r.Optional,
			CommandParent: r.CommandParent,
		})
	}
	return &pb.Capabilities{
		Calver:    calver,
		Provided:  out,
		SchemaCue: body,
		Requires:  reqs,
	}, nil
}
