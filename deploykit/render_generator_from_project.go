package deploykit

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// render_generator_from_project.go -- the SHARED construction source for a deploykit.Generator
// from a spec.ResolvedProject envelope. BOTH candy/plugin-build (the box-build render DRIVE) AND
// candy/plugin-deploy-pod (the pod-overlay render) call this ONE helper -- R3/DRY: ONE construction
// source, so the box build and the pod-overlay build construct their deploykit.Generator identically
// from the resolved-project envelope.
//
// The render reaches the host for NOTHING. Every seam that would need it -- RenderService, the
// detection/external builder resolves, ValidateEgress, RewriteHeaderCopy, LocalPkg and
// ensure-builders -- is PURE registry resolve+Invoke dispatch, or pure data plus host-fs I/O over
// the CandyModel envelope, or a direct call: LocalPkg's caller builds the step from dg.Candies/dg.Boxes,
// and the inline resolve is the SAME OpResolve peer-dispatch resolveBuilderStage runs for the
// detection and external legs. The connect is the plugin's declared manifest (the host's generic
// connectPluginByWordRef Pass-2), which every plugin can request. So there is no
// renderSeamCaller.hostBuild and no host-side render seam; only the relayed resolve/validate rows
// remains.

// renderSeamCaller holds the two dispatch primitives every wired seam needs (the venue executor
// + its context) so NewRenderGeneratorFromProject's own body stays a flat field-assignment list
// (R3 — the marshal/dispatch/decode boilerplate lives in ONE place, not repeated per seam).
type renderSeamCaller struct {
	ctx       context.Context
	ex        *sdk.Executor
	identity  spec.Ref
	reference map[string]spec.Resolved
}

// validateEgress dispatches the egress `validate` row over the relay and turns its error-severity
// diagnostics into an error (D-PROTO-6: the answer is judged at receipt).
func (c renderSeamCaller) validateEgress(kind, label, mode, data string) error {
	in, err := sdk.NewNodeInput(c.identity, c.reference, map[string]string{"kind": kind, "label": label, "mode": mode, "data": data})
	if err != nil {
		return fmt.Errorf("validate egress %s: %w", label, err)
	}
	resJSON, err := c.ex.Validate(c.ctx, "kind:egress", in)
	if err != nil {
		return fmt.Errorf("validate egress %s: %w", label, err)
	}
	var reply struct {
		Diagnostic []spec.Diagnostic `json:"diagnostic"`
	}
	if len(resJSON) > 0 {
		if uerr := json.Unmarshal(resJSON, &reply); uerr != nil {
			return fmt.Errorf("validate egress %s: decode reply: %w", label, uerr)
		}
	}
	for _, d := range reply.Diagnostic {
		if d.Severity == "error" {
			return fmt.Errorf("%s", d.Message)
		}
	}
	return nil
}

// resolveBuilderStage is the SHARED resolve+decode for a builder node leg (R3): marshal the render
// context as the node body, relay the `resolve` row to `kind:<word>`, decode the reply UNVALIDATED
// — the caller enforces the emptiness rule appropriate to its path. It serves ALL THREE builder
// legs: detection, external_builder:, and inline.
func (c renderSeamCaller) resolveBuilderStage(word string, in spec.BuilderResolveInput, img *spec.ResolvedBox) (spec.BuilderResolveReply, error) {
	var reply spec.BuilderResolveReply
	nodeIn, err := sdk.NewNodeInput(c.identity, c.reference, struct {
		Input spec.BuilderResolveInput `json:"input"`
		Env   spec.BuildEnv            `json:"env"`
	}{Input: in, Env: spec.BuildEnv{Distros: img.Tags, Image: img.Name}})
	if err != nil {
		return reply, fmt.Errorf("builder resolve input: %w", err)
	}
	resJSON, ierr := c.ex.Resolve(c.ctx, "kind:"+word, nodeIn)
	if ierr != nil {
		return reply, ierr
	}
	if uerr := json.Unmarshal(resJSON, &reply); uerr != nil {
		return reply, fmt.Errorf("decode resolve reply: %w", uerr)
	}
	// DESIGN §4.4 / D-PROTO-6: the answer is judged against its definition at receipt, so a
	// plugin built against an older reply contract fails HERE, naming the field — never coerced.
	if verr := ValidateBuilderResolveReply(word, reply); verr != nil {
		return reply, verr
	}
	return reply, nil
}

// renderService materializes one named #Service via candy/plugin-init's service-render row +
// egress-gates it — direct dispatch. BuildServiceRenderContext is the SAME pure projection
// compile_service_steps.go's deploy-time renderServiceViaSeam uses — that call site is now a
// THIN wrapper delegating HERE.
func (c renderSeamCaller) renderService(name string, entry *spec.Service, def *spec.ResolvedInit, ctx spec.ServiceRenderContext) (*spec.RenderedService, error) {
	if entry == nil {
		return nil, fmt.Errorf("RenderService: nil entry")
	}
	if def == nil || def.ServiceSchema == nil {
		return nil, fmt.Errorf("RenderService: init system has no service_schema")
	}
	ctx = spec.BuildServiceRenderContext(name, entry, ctx)
	nodeIn, err := sdk.NewNodeInput(c.identity, c.reference, spec.InitResolveRequest{Render: &spec.ServiceRenderInput{Init: def.Raw, Ctx: ctx}})
	if err != nil {
		return nil, err
	}
	resJSON, err := c.ex.Resolve(c.ctx, "kind:init", nodeIn)
	if err != nil {
		return nil, err
	}
	var reply spec.ServiceRenderReply
	if len(resJSON) > 0 {
		if uerr := json.Unmarshal(resJSON, &reply); uerr != nil {
			return nil, fmt.Errorf("resolve service %s: decode reply: %w", name, uerr)
		}
	}
	rendered := reply.Rendered
	if rendered == nil {
		rendered = &spec.RenderedService{}
	}
	if rendered.UnitText != "" {
		if err := c.validateEgress("rendered_text", "service-unit:"+name, "text", rendered.UnitText); err != nil {
			return nil, err
		}
	}
	return rendered, nil
}

// NewRenderGeneratorFromProject constructs a deploykit.Generator from the resolved-project
// envelope + wires the host-coupled seams (the host callbacks the render still needs). It
// returns the Generator (the build order is the caller's responsibility — plugin-build computes
// it from the reply, plugin-deploy-pod computes the overlay candies from the live plans).
func NewRenderGeneratorFromProject(ctx context.Context, ex *sdk.Executor, rp *spec.ResolvedProject, dir string, devLocalPkg bool, localPkgBuild *spec.LocalPkgBuildContext, identity spec.Ref, reference map[string]spec.Resolved) (*Generator, error) {
	if rp == nil {
		return nil, fmt.Errorf("render: no resolved-project envelope")
	}

	dg := NewRenderGenerator()
	dg.Dir = dir
	dg.Tag = "" // tag is not needed for render (labels use EffectiveVersion)
	dg.BuildDir = filepath.Join(dir, ".build")
	dg.Containerfiles = make(map[string]string)
	dg.GlobalOrder = rp.GlobalOrder
	dg.RequestedBoxes = nil // the order is already filtered by the host
	dg.LocalPkgBuild = localPkgBuild

	// Build the CandyModel map from the envelope.
	dg.Candies = EnvelopeCandyModels(rp)
	if devLocalPkg {
		node, err := DevPackagingNode(dg.Candies)
		if err != nil {
			return nil, err
		}
		dg.DevPackaging = node
	}

	// Build the Boxes map from the envelope (re-attach build-render caches).
	dg.Boxes = make(map[string]*buildkit.ResolvedBox, len(rp.Boxes))
	for name, v := range rp.Boxes {
		dg.Boxes[name] = NewSpecResolvedBox(v, rp.Distro, rp.Builder)
	}

	// --- wire the seams ---
	c := renderSeamCaller{ctx: ctx, ex: ex, identity: identity, reference: reference}

	// CollectBoxEndpoints / CollectBoxVolume: from the envelope view (pre-computed by the host projector).
	dg.CollectBoxEndpoints = func(boxName string) (map[string]spec.Endpoint, error) {
		if v, ok := rp.Boxes[boxName]; ok {
			return v.Endpoints, nil
		}
		return nil, nil
	}
	dg.CollectBoxVolume = func(boxName, home string) ([]VolumeMount, error) {
		v, ok := rp.Boxes[boxName]
		if !ok {
			return nil, nil
		}
		result := make([]VolumeMount, len(v.Volumes))
		for i := range v.Volumes {
			result[i] = VolumeMount{VolumeName: v.Volumes[i].VolumeName, ContainerPath: v.Volumes[i].ContainerPath}
		}
		return result, nil
	}

	// ValidateEgress / ValidateTextEgress: direct peer-dispatch.
	dg.ValidateEgress = func(kind, label string, data []byte) error {
		return c.validateEgress(kind, label, "bytes", string(data))
	}
	dg.ValidateTextEgress = func(label, text string) error {
		return c.validateEgress("rendered_text", label, "text", text)
	}

	// RenderService: direct peer-dispatch.
	dg.RenderService = c.renderService

	// ExternalizedBuilders: from the envelope (the registry D-FACT).
	dg.ExternalizedBuilders = rp.ExternalizedBuilders

	// RewriteHeaderCopyForRemote: pure data + host-fs I/O over dg.Candies (already exposes
	// Remote/SourceDir/SubPathPrefix/Name via the CandyModel interface, K3) — no host callback
	// needed at all.
	dg.RewriteHeaderCopyForRemote = func(headerCopy string) (string, error) {
		return rewriteHeaderCopyForRemote(dg.Candies, dir, dg.BuildDir, headerCopy)
	}

	// RenderLocalPkgImageInstall: direct call, NO host round-trip. The caller (candy_steps.go) already builds
	// the step via CompileLocalPkgStep(layer, img, HostContext{}) using dg.Candies/dg.Boxes —
	// data ALREADY present in this envelope-hydrated Generator — so RenderLocalPkgImageInstall
	// needs nothing the host has that the plugin doesn't; it operates purely on the step it's
	// given (deploykit.RenderLocalPkgImageInstall, sdk/deploykit/localpkg.go).
	dg.RenderLocalPkgImageInstall = RenderLocalPkgImageInstall

	// ResolveInlineBuilder: direct peer-dispatch — the LAST render seam to shed
	// its host round-trip. It is the SAME resolveBuilderStage the detection/external legs below use;
	// only the reply field it reads (InlineFragment, spliced in-candy) and its emptiness rule differ.
	// There is no separate connect step: resolveBuilderStage's ExtraRef carries the canonical
	// plugin-candy ref, so the host connects on demand during this very Invoke.
	dg.ResolveInlineBuilder = func(candyName, builderName string, bDef *buildkit.BuilderDef, ctx2 *spec.BuildStageContext, img *spec.ResolvedBox) (string, error) {
		// The resolve input carries the candy's INTRINSIC bare name, never the map key — they
		// diverge for a REMOTE candy (keyed by its fully-qualified ref). A host seam here would read
		// it the same way (g.Candies[candyName].GetName()); the error messages keep using the key,
		// also as before.
		bare := candyName
		if layer := dg.Candies[candyName]; layer != nil {
			bare = layer.GetName()
		}
		in := spec.BuilderResolveInputFrom(bare, builderName, bDef, ctx2)
		reply, err := c.resolveBuilderStage(builderName, in, img)
		if err != nil {
			return "", fmt.Errorf("candy %q: inline builder %q resolve: %w", candyName, builderName, err)
		}
		if strings.TrimSpace(reply.InlineFragment) == "" {
			return "", fmt.Errorf("candy %q: inline builder %q returned an empty OpResolve inline fragment", candyName, builderName)
		}
		return reply.InlineFragment, nil
	}

	// ResolveDetectionBuilderStage / ResolveExternalBuilderStage: direct peer-dispatch.
	dg.ResolveDetectionBuilderStage = c.resolveBuilderStage
	dg.ResolveExternalBuilderStage = func(word, candyName string, img *spec.ResolvedBox) (spec.BuilderResolveReply, error) {
		reply, err := c.resolveBuilderStage(word, spec.BuilderResolveInput{Candy: candyName}, img)
		if err != nil {
			return spec.BuilderResolveReply{}, err
		}
		if strings.TrimSpace(reply.Stage) == "" {
			return spec.BuilderResolveReply{}, fmt.Errorf("external builder %q returned an empty OpResolve stage — it has no build-context builder", word)
		}
		return reply, nil
	}

	// EmitBakedPlugins: direct call — the build is
	// 100% pure os/exec (proven by the already-moved ensureCharlyBinaryFresh), so this needs no
	// host round-trip at all; there is no host-side "bake-plugins" seam.
	dg.EmitBakedPlugins = func(b *strings.Builder, boxName string, candyOrder []string) error {
		return EmitBakedPlugins(ctx, b, dg.BuildDir, boxName, candyOrder, dg.Candies)
	}

	return dg, nil
}
