package deploykit

import (
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// Generator is the build-mode RENDER engine, homed in sdk/deploykit (P8).
//
// WHY deploykit and not buildkit: the render calls the build-compile helpers
// resolveCascadePackages / compileLocalPkgStep / compileShellSnippetSteps
// (sdk/deploykit/install_build.go) and reads deploykit.CandyModel. The import
// DAG is one-way deploykit→buildkit, so a buildkit-hosted render would cycle.
// deploykit already holds the build-compile foundation, so the render belongs
// here; buildkit stays the low keystone layer (ResolvedBox, RenderTemplate).
//
// The render operates over CandyModel (never the charly-side *Candy) and over
// buildkit.ResolvedBox. Every host-coupled dependency the render needs — the
// Config/Candy-graph label aggregators (CollectBox*/Collect*/Aggregate*), init
// resolution (ActiveInit/ResolveInitSystem), the registry/plugin Invoke legs
// (ensureBuildersConnected, OpResolve/OpEmit), the registry image probe
// (InspectImageUser), and the few Config/BoxConfig reads — is threaded
// in as a function-value SEAM field (added compiler-driven as each render
// method is relocated onto this type). The charly-side resolve half
// (NewGenerator: LoadConfig/ScanAllCandy/loadProjectPlugins/ResolveAllBox/
// ComputeIntermediates/GlobalCandyOrder) constructs this value and wires the
// seams from the existing core functions; the podman orchestration
// (runBoxBuild/runBoxGenerate/push/retry/manifest) lives in candy/plugin-build
// and drives the build, calling back HostBuild for this host-side render.
type Generator struct {
	Dir     string
	Candies map[string]CandyModel
	Tag     string
	Boxes   map[string]*buildkit.ResolvedBox
	// CandyNeeds is each candy's RESOLVED need (spec.CandyView.Need), filled by the host
	// (charly's toDeploykit) from the resolved project. buildBakedMetadata unions it with the
	// box's Need into the ai.opencharly.need label (D-HW-1, D-CAP-6): the host resolves, the
	// generator formats, and the plugin-build path reads the precomputed BakedMetadata.
	CandyNeeds     map[string]spec.Need
	BuildDir       string
	Containerfiles map[string]string // cached content per image (build pipes via stdin)
	GlobalOrder    []string          // popularity-weighted global candy order for cache reuse
	RequestedBoxes []string          // scopes which Containerfiles Generate() writes; empty = all

	// DevPackaging is the charly-packaging node a check instance's image build installs the build
	// under test from (D-CHK-4) — resolved from the envelope (DevPackagingNode) for a check
	// instance, nil otherwise. See RenderLocalPkgImageInstall (localpkg.go).
	DevPackaging spec.CandyReader

	// LocalPkgBuild is the dev-local-pkg build context: the in-development binary
	// + plugins + CalVer + arch + charly.yml the release-package plugin builds
	// the in-development package from (the `--dev-local-pkg` build path). Set by
	// the check-bed runner (charly core) for a check instance; nil → the
	// executor discovers defaults (the registered charly CLI and its build,
	// runtime.GOARCH, the welded plugins dir, `<CandyDir>/charly.yml`).
	LocalPkgBuild *spec.LocalPkgBuildContext

	// Config + InitConfig are the RESOLVE-side inputs the host render-prep pass
	// (RenderPrepBox/RenderPrepAll in render_prep.go, K3-U3) reads to fill the
	// per-box build-render caches (RenderCandyOrder/CandyCaps/ActiveInits/
	// InitSystem/InitDef/BakedMetadata) before the resolved-project envelope is
	// projected. The host (charly's toDeploykit) sets both from its resolved state;
	// the plugin-build render path (NewRenderGeneratorFromProject) leaves them nil
	// and reads the pre-computed caches from the envelope instead, so it never
	// invokes render-prep.
	Config     *spec.Config
	InitConfig *buildkit.InitConfig

	// Content is how render-prep asks the content kinds what their owned nodes contribute to a box
	// (ops.OpContent; owned_content.go). The plugin driving the build wires Ask to InvokeProvider and
	// Kinds to the envelope's content_kinds; empty Kinds means no kind contributes.
	Content OwnedContentSource

	// externalBuilderReplies caches each candy's external-builder OpResolve reply
	// for ONE image (Invoked once per candy); RESET per image.
	externalBuilderReplies map[string]spec.BuilderResolveReply
	// detectionBuilderReplies caches each (candy, builder) DETECTION-builder
	// OpResolve reply for ONE image (Invoked once per (candy, builder)); RESET per image.
	detectionBuilderReplies map[string]spec.BuilderResolveReply

	// --- HOST-COUPLED SEAMS (P8) ---
	// The render's host-side dependencies, threaded as function values by the core
	// resolve half (charly's g.toDeploykit()). Each wraps a core mechanism the render
	// reaches THROUGH the seam so no render-specific per-kind code stays in charly.

	// EmitPluginOp dispatches a non-"command" plugin verb op through the core
	// Provider registry: a ProvisionActor returns (script, true, nil) so emitTasks
	// emits it via EmitCmd; any other provider returns (fragment, false, nil) so
	// emitTasks writes it verbatim. The Provider registry + OpEmit dispatch (and its
	// error strings) STAY CORE; charly's toDeploykit() wires this closure. Op =
	// vmshared.Op = spec.Op.
	EmitPluginOp func(op *spec.Op, img *spec.ResolvedBox) (out string, isScript bool, err error)

	// CollectBoxEndpoints returns a box's endpoints by name. The host wires this seam to
	// deploykit.CollectBoxEndpoints(cfg, layers, boxName) (endpoints_collect.go); the seam
	// remains so the render generator need not carry the resolved config.
	CollectBoxEndpoints func(boxName string) (map[string]spec.Endpoint, error)

	// ValidateEgress gates a hand-built config (traefik routes, …) against the
	// egress CUE schemas before it is written into the build context — mode "bytes".
	// NewRenderGeneratorFromProject wires this to renderSeamCaller.validateEgress
	// (render_generator_from_project.go), a direct verb:egress InvokeProvider peer
	// dispatch — verb:egress is compiled-in, no host round-trip needed.
	ValidateEgress func(kind, label string, data []byte) error

	// ValidateTextEgress gates a rendered TEXT artifact (the Containerfile — rejects the
	// "<no value>" template-failure marker) against the rendered_text constraint — mode
	// "text". Distinct from ValidateEgress (bytes) because the Containerfile is a rendered
	// string, not a YAML/JSON blob (#67 render-DRIVE move). Same wiring/dispatch mechanism
	// as ValidateEgress above, just the "text" mode.
	ValidateTextEgress func(label, text string) error

	// RenderService materializes a ServiceEntry into a RenderedService via
	// candy/plugin-init's OpResolve (the init-system template knowledge lives in
	// the plugin) and egress-gates the unit text. NewRenderGeneratorFromProject wires
	// this to renderSeamCaller.renderService (render_generator_from_project.go) — direct
	// kind:init + verb:egress InvokeProvider peer dispatch, no host round-trip (both are
	// compiled-in). compile_service_steps.go's renderServiceViaSeam reuses THIS SAME
	// renderSeamCaller.renderService now, so both the build-time (this field) and
	// deploy-time paths share one implementation. Used by GenerateInitFragments
	// (fragment_assembly model).
	RenderService func(entry *spec.ServiceEntry, def *spec.ResolvedInit, ctx spec.ServiceRenderContext) (*spec.RenderedService, error)

	// RewriteHeaderCopyForRemote rewrites a stage_header_copy COPY line so its
	// source points at a materialized remote build-config asset (host fs write).
	// Wraps core rewriteHeaderCopyForRemote → materializeBuildConfigAsset (host
	// fs, stays core). Used by EmitInitFragmentStages.
	RewriteHeaderCopyForRemote func(headerCopy string) (string, error)

	// ExternalizedBuilders is the set of builder words whose inline render crosses
	// to a plugin's OpResolve (vs the embedded builder: vocabulary install_template).
	// Wired from core's externalizedBuilders registry fact. Read by WriteCandySteps
	// to pick the inline-builder branch.
	ExternalizedBuilders map[string]bool

	// RenderLocalPkgImageInstall renders a check instance's install of the build under test for
	// the image build (D-CHK-4): the package is built on the HOST via the release-package plugin
	// (localPkgBuild; nil → discovered defaults) and COPY+installed. A PURE sdk/deploykit function
	// (deploykit.RenderLocalPkgImageInstall in localpkg.go) — NOT a host-coupled seam like its
	// siblings above; the bare constructor wires it directly. Used by WriteCandySteps.
	RenderLocalPkgImageInstall func(step *LocalPkgInstallStep, localPkgBuild *spec.LocalPkgBuildContext, imageDir, boxName string) (string, error)

	// ResolveInlineBuilder OpResolves an externalized INLINE builder and returns its in-candy
	// fragment (C10 InlineFragment) — plugin-side peer-dispatch since K-wave 2 cone R1, sharing the
	// ONE resolveBuilderStage its detection/external siblings below use (R3). The builder plugin is
	// connected on demand by that Invoke itself (ops.InvokeProviderOpts.ExtraRef), which is why no
	// separate EnsureBuildersConnected seam sits beside it any more. Used by WriteCandySteps.
	ResolveInlineBuilder func(candyName, builderName string, bDef *buildkit.BuilderDef, ctx *spec.BuildStageContext, img *spec.ResolvedBox) (inlineFragment string, err error)

	// ResolveDetectionBuilderStage resolves + Invokes an externalized DETECTION-builder
	// plugin's OpResolve build leg for one (candy, builder), returning the rendered
	// BuilderResolveReply. deploykit builds the render context (BuildStageContext +
	// builderResolveInputFrom) and passes the serializable input; the seam does the
	// registry ResolveBuilder + OpResolve Invoke (its "not connected" error preserved
	// byte-exact). Wraps core resolveDetectionBuilder's registry half. Used by EmitBuilderStages.
	ResolveDetectionBuilderStage func(builderName string, in spec.BuilderResolveInput, img *spec.ResolvedBox) (spec.BuilderResolveReply, error)

	// ResolveExternalBuilderStage resolves + Invokes an `external_builder:`-selected
	// out-of-tree builder provider's OpResolve, returning the reply (non-empty Stage
	// required). The seam does registry ResolveBuilder + the *grpcProvider assertion +
	// the minimal-input Invoke (all its error strings preserved byte-exact). Wraps core
	// resolveExternalBuilder + its provider resolution. Used by EmitExternalBuilderStages.
	ResolveExternalBuilderStage func(word, candyName string, img *spec.ResolvedBox) (spec.BuilderResolveReply, error)

	// EmitBakedPlugins bakes each composing candy's `bake_plugin:` out-of-tree plugin
	// binaries into the FINAL image at /usr/lib/charly/plugins/. The deploykit render
	// calls this seam post-main-FROM (after EmitExternalBuilderArtifacts). The host
	// (live path) wires the charly emitBakedPlugins closure; plugin-build calls
	// deploykit.EmitBakedPlugins directly. Used by generateContainerfile.
	EmitBakedPlugins func(b *strings.Builder, boxName string, candyOrder []string) error

	// CollectBoxVolume returns an image's aggregated volume mounts. Wraps the core
	// CollectBoxVolume(cfg, layers, boxName, home, nil) aggregator (which reads the core
	// Config + Candy graph — RESOLVE-side, stays core). Used by generateDataImageContainerfile.
	CollectBoxVolume func(boxName string, home string) ([]VolumeMount, error)
}

// NewRenderGenerator constructs a render Generator with its unexported per-image
// reply caches initialized. The caller (charly's g.toDeploykit()) sets the
// exported data fields + seam function values directly on the returned value —
// the caches cannot be set cross-package, which is the whole reason this
// constructor exists.
func NewRenderGenerator() *Generator {
	return &Generator{
		externalBuilderReplies:  make(map[string]spec.BuilderResolveReply),
		detectionBuilderReplies: make(map[string]spec.BuilderResolveReply),
	}
}
