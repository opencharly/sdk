package deploykit

import (
	"fmt"
	"reflect"

	"github.com/opencharly/spec/spec"
)

// capabilities.go — the image's runtime contract (moved from charly/capabilities.go,
// FLOOR-SLIM Unit 4: zero registry/LoadUnified coupling, pure over spec.BoxMetadata +
// ExtractMetadata, both already sdk-portable). Every field listed here MUST have an OCI
// label home (CapabilityLabelMap below). This is the "what can this image do, what does
// it need, what does it provide" view baked into OCI labels at build time and read back
// at deploy time, with no dependence on the source repo's charly.yml. The self-deploy
// invariant (`charly deploy from-box`) depends on this list being complete.
//
// There is no separate `Capabilities` type: a bare alias is ZERO-ALIASES residue per the
// kernel/plugin boundary law — an alias is always an R-item regardless of what it aliases —
// so every consumer references spec.BoxMetadata directly.

// CapabilityLabelMap names every OCI label that participates in the capabilities
// contract. Maintained alongside spec.BoxMetadata — adding a field to spec.BoxMetadata
// without adding an entry here trips the completeness check below and breaks the build.
var CapabilityLabelMap = map[string]string{
	// Identity
	"Box":          spec.LabelBox,
	"Version":      spec.LabelVersion,
	"Registry":     spec.LabelRegistry,
	"Bootc":        spec.LabelBootc,
	"Status":       spec.LabelStatus,
	"Info":         spec.LabelInfo,
	"CandyVersion": spec.LabelCandyVersion,

	// Account
	"UID":  spec.LabelUID,
	"GID":  spec.LabelGID,
	"User": spec.LabelUser,
	"Home": spec.LabelHome,

	// Ports / volumes / aliases / routes
	"Endpoint":  spec.LabelEndpoint,
	"PortRelay": spec.LabelPortRelay,
	"Volume":    spec.LabelVolume,
	"Alias":     spec.LabelAlias,
	"Route":     spec.LabelRoute,

	// Needs — the box's declared need (D-HW-1, D-CAP-6), emitted as ai.opencharly.need.
	"Need": spec.LabelNeed,

	// Security
	"Security": spec.LabelSecurity,

	// Networking — image-declared network mode. Tunnel / DNS moved to
	// DeployNode in schema v4 (deployment choices, no image-declaration
	// meaning); `acme_email` has since been retired from the contract
	// (opencharly/spec#379).
	"Network": spec.LabelNetwork,

	// Env / vars
	"Env":        spec.LabelEnv,
	"EnvCandy":   spec.LabelEnvCandy,
	"PathAppend": spec.LabelPathAppend,

	// Init — auto-detected from candies (see init_config.go ResolveInitSystem).
	// Engine moved to DeployNode in schema v4 (deploy-host choice).
	"Init":         spec.LabelInit,
	"InitDef":      spec.LabelInitDef,
	"Service":      spec.LabelService,
	"ServiceNames": spec.LabelInit,

	// Distro + build formats + builder provides
	"Distro":      spec.LabelPlatformDistro,
	"BuildFormat": spec.LabelPlatformFormat,
	"Builder":     spec.LabelBuilderUse,
	"Build":       spec.LabelBuilderProvide,

	// Hooks
	"Hook": spec.LabelHook,

	// Skills (the composed candies' skill definitions — readable from the image, no fetch;
	// the ai.opencharly.skill key's wire shape migrated from a dead doc-pointer URL to the
	// JSON skill array — singular wire name per the list-label convention)
	"Skills": spec.LabelSkill,

	// Data seeding
	"DataEntries": spec.LabelDataEntries,
	"DataImage":   spec.LabelDataBox,

	// Env / secret / MCP dependency graph
	"EnvProvide":       spec.LabelEnvProvide,
	"EnvRequire":       spec.LabelEnvRequire,
	"EnvAccept":        spec.LabelEnvAccept,
	"SecretAccept":     spec.LabelSecretAccept,
	"SecretRequire":    spec.LabelSecretRequire,
	"Secret":           spec.LabelSecret,
	"MCPProvide":       spec.LabelMCPProvide,
	"AgentProvide":     spec.LabelAgentProvide,
	"TerminalProfiles": spec.LabelTerminalProfiles,
	"MCPRequire":       spec.LabelMCPRequire,
	"MCPAccept":        spec.LabelMCPAccept,

	// plan-shaped self-description — three-section (candy/box/deploy)
	// LabelDescriptionSet. The description label set is additive; the
	// Info/Status fields remain on spec.BoxMetadata alongside it.
	"Description": spec.LabelDescription,

	// Shell-init manifest — three-section (candy/box/deploy) per-shell
	// rc-snippet contributions. 2026-05 cutover. Read by `charly box
	// inspect` and `charly deploy from-box`; the Deploy section is
	// permanently empty today — the deploy-scope `shell:` overlay
	// authoring field was retired (validation-correctness batch): its
	// would-be merge, MergeDeployShell, never had a production caller.
	"Shell": spec.LabelShell,

	// Acceptance-depth rung (none|build|noagent|agent) gating how deep
	// `charly check run <bed>` drives this box. See check_level.go.
	"CheckLevel": spec.LabelCheckLevel,
}

// DeployOnlyCapabilityFields are spec.BoxMetadata fields that are NOT baked as OCI labels
// by design — they're populated from charly.yml overlays (or deploy-host config) and have
// no image-declaration meaning. The completeness check exempts them from
// CapabilityLabelMap mapping.
//
// This list codifies the schema v4 migration note on labels.go: "Tunnel / DNS /
// Engine moved to DeployNode". The fields stay on spec.BoxMetadata because
// deploy-mode commands still consume them after MergeDeployOntoMetadata runs — but they
// never round-trip through OCI labels. (`AcmeEmail` was on this list until
// opencharly/spec#379 retired the field from the contract altogether.)
var DeployOnlyCapabilityFields = map[string]bool{
	"Tunnel": true,
	"DNS":    true,
	"Engine": true,
	// Vars is a candy's declared substitution variables. It is AUTHORING data, not an
	// image-declaration capability: a check step receives its candy's var: from its
	// description (LabeledDescription.Vars), there is nothing for a pushed image to
	// advertise, and `charly deploy from-box` reconstructs a deployment, not the source a
	// bed tests. Exempt because it never round-trips through OCI labels.
	"Vars": true,
}

// CheckCapabilityLabelCompleteness returns an error listing any spec.BoxMetadata exported
// field that lacks an entry in CapabilityLabelMap. Called from
// TestCapabilityLabelCompleteness to fail the build when a field is added without a label
// mapping.
func CheckCapabilityLabelCompleteness() error {
	rt := reflect.TypeFor[spec.BoxMetadata]()
	var missing []string
	for field := range rt.Fields() {
		name := field.Name
		if DeployOnlyCapabilityFields[name] {
			continue
		}
		if _, ok := CapabilityLabelMap[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("spec.BoxMetadata fields without CapabilityLabelMap entry: %v", missing)
	}
	return nil
}

// CapabilitiesFromLabels is the source-less loader used by `charly deploy from-box`:
// given only an engine + image ref, pull OCI labels via inspect and produce a
// spec.BoxMetadata struct. No charly.yml, no source repo access required. Errors
// propagate ErrImageNotLocal when appropriate (caller can wrap with a "run charly box
// pull" hint).
func CapabilitiesFromLabels(engine, imageRef string) (*spec.BoxMetadata, error) {
	meta, err := ExtractMetadata(engine, imageRef)
	if err != nil {
		return nil, err
	}
	if meta == nil {
		return nil, fmt.Errorf("image %q has no ai.opencharly labels (not an opencharly image?)", imageRef)
	}
	return meta, nil
}
