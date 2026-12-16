package deploykit

// compile_service_steps.go — the service compile step: lowers a candy's init-neutral service map
// into install steps, rendering a custom systemd entry's unit text through the init plugin.
//
// The services are one init-neutral entry per name (D-CANDY-3, spec/schema/candy.cue
// #Service): a map keyed by the service's name, an entry WITHOUT `exec:` naming the unit the
// OS package ships, and an entry WITH `exec:` a custom service the init system's template
// renders. The filtering/scope decision below is a pure function of that map and the target
// venue. Rendering a systemd CUSTOM entry's unit text needs no host round trip: kind:init's
// resolve row is reachable through the connected-plugin dispatch, so renderServiceViaSeam is
// a THIN wrapper over render_generator_from_project.go's renderSeamCaller.renderService —
// that caller already implements the EXACT service-render sequence for the build-time
// init-assembly path, so this deploy-time call site reuses it rather than duplicating the
// marshal/dispatch/decode boilerplate a second time in the same package.

import (
	"context"
	"fmt"
	"sort"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
)

// CompileServiceSteps lowers a candy's services map into install steps.
func CompileServiceSteps(ctx context.Context, ex *sdk.Executor, layer CandyModel, img *ResolvedBox, hostCtx HostContext) ([]InstallStep, error) {
	var out []InstallStep
	initIsSystemd := hostCtx.MachineVenue

	services := ResolveContent(layer, img).Services
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)

	// Service home, like shell-snippet home, must be the DESTINATION user's home —
	// not the build host's. For host/vm deploys defer it via the {{.Home}} token
	// (InstallPlan.ResolveHome substitutes the real guest/host home at emit); for a
	// container-systemd build the image's resolved Home is the runtime home.
	renderCtx := spec.ServiceRenderContext{Candy: layer.GetName(), SystemUnitDir: "/etc/systemd/system"}
	svcHome := img.Home
	if hostCtx.MachineVenue {
		svcHome = HomeToken
	}
	if svcHome != "" {
		renderCtx.Home = svcHome
		renderCtx.UserUnitDir = svcHome + "/.config/systemd/user"
	}

	for _, name := range names {
		entry := services[name]
		scope := spec.ScopeSystem
		if entry.EffectiveScope() == "user" {
			scope = spec.ScopeUser
		}

		// An entry without `exec:` is the unit the OS package ships.
		if entry.Exec == "" {
			// supervisord can't consume systemd packaged units.
			if !initIsSystemd {
				continue
			}
			out = append(out, &ServicePackagedStep{
				Unit:        EnsureServiceSuffix(name),
				TargetScope: scope,
				Enable:      true,
				CandyName:   layer.GetName(),
			})
			continue
		}

		step := &ServiceCustomStep{
			Name:        fmt.Sprintf("charly-%s-%s", layer.GetName(), name),
			TargetScope: scope,
			Enable:      true,
			CandyName:   layer.GetName(),
		}

		// On systemd targets, pre-render the unit text now so the executor
		// doesn't need a lazy fallback. On supervisord targets, the supervisord
		// init pipeline renders its own fragment — leave UnitText empty.
		if initIsSystemd && hostCtx.ActiveInitName == "systemd" && hostCtx.ActiveInit != nil {
			rendered, rerr := renderServiceViaSeam(ctx, ex, step.Name, &entry, hostCtx.ActiveInit, renderCtx, spec.Ref(hostCtx.ActiveInitName), map[string]spec.Resolved{})
			if rerr != nil {
				return nil, fmt.Errorf("candy %s: service %q: %w", layer.GetName(), name, rerr)
			}
			if rendered == nil || rendered.UnitText == "" {
				return nil, fmt.Errorf("candy %s: service %q: the render returned no unit text", layer.GetName(), name)
			}
			step.UnitText = rendered.UnitText
			step.UnitPath = rendered.UnitPath
		}

		out = append(out, step)
	}
	return out, nil
}

// renderServiceViaSeam renders one entry into a RenderedService. It is a THIN wrapper over
// renderSeamCaller.renderService (render_generator_from_project.go) — the build-time
// init-assembly path's own service-render sequence, reused verbatim instead of duplicating
// it. A nil ex is a caller bug (CompileServiceSteps only calls this when it is already known
// non-nil) — renderSeamCaller.renderService returns a clear error rather than panicking.
func renderServiceViaSeam(ctx context.Context, ex *sdk.Executor, name string, entry *spec.Service, def *spec.ResolvedInit, rctx spec.ServiceRenderContext, identity spec.Ref, reference map[string]spec.Resolved) (*spec.RenderedService, error) {
	if ex == nil {
		return nil, fmt.Errorf("render-service: no host reverse channel (command not compiled-in?)")
	}
	return renderSeamCaller{ctx: ctx, ex: ex, identity: identity, reference: reference}.renderService(name, entry, def, rctx)
}
