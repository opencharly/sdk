package deploykit

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// SystemEnableContext is the render context for an init system's
// system_enable_template (the distro-shipped units to enable). Relocated (P8).
type SystemEnableContext struct {
	Units []string
}

// InitRenderAssemblyTemplate renders an init system's assembly_template (the step
// that assembles contributed unit fragments). Relocated from charly (P8).
func InitRenderAssemblyTemplate(def *spec.ResolvedInit) (string, error) {
	if def.AssemblyTemplate == "" {
		return "", nil
	}
	return buildkit.RenderTemplate("assembly", def.AssemblyTemplate, nil)
}

// InitRenderSystemEnableTemplate renders the system_enable_template for the given
// distro-shipped units. Relocated from charly (P8).
func InitRenderSystemEnableTemplate(def *spec.ResolvedInit, units []string) (string, error) {
	if def.SystemEnableTemplate == "" || len(units) == 0 {
		return "", nil
	}
	ctx := SystemEnableContext{Units: units}
	return buildkit.RenderTemplate("system-enable", def.SystemEnableTemplate, ctx)
}

// InitRenderPostAssemblyTemplate renders the post_assembly_template (e.g. bootc
// container lint). Relocated from charly (P8).
func InitRenderPostAssemblyTemplate(def *spec.ResolvedInit) (string, error) {
	if def.PostAssemblyTemplate == "" {
		return "", nil
	}
	return buildkit.RenderTemplate("post-assembly", def.PostAssemblyTemplate, nil)
}

// RelayContext is the template context for relay_template rendering.
type RelayContext struct {
	Port      spec.Port
	Transport string
	CandyName string
	Index     int
}

// StageFragmentContext is the template context for stage_fragment_copy rendering.
type StageFragmentContext struct {
	BoxName     string
	FragmentDir string
	FileName    string
}

// InitHasRelayTemplate reports whether this init definition has a relay template.
// Relocated from charly (P8).
func InitHasRelayTemplate(def *spec.ResolvedInit) bool {
	return def.RelayTemplate != ""
}

// InitRenderStageFragmentCopy renders the stage_fragment_copy template.
// Relocated from charly (P8).
func InitRenderStageFragmentCopy(def *spec.ResolvedInit, boxName, fileName string) (string, error) {
	if def.StageFragmentCopy == "" {
		return "", nil
	}
	ctx := StageFragmentContext{
		BoxName:     boxName,
		FragmentDir: def.FragmentDir,
		FileName:    fileName,
	}
	return buildkit.RenderTemplate("stage-fragment-copy", def.StageFragmentCopy, ctx)
}

// relayFragmentName names one relayed port's init fragment. The writer and the Containerfile's
// COPY line both take it from here.
func relayFragmentName(index int, relay spec.RelayPort) string {
	return fmt.Sprintf("%02d-relay-%d-%s.conf", index, relay.Port, relay.Transport)
}

// InitRenderRelayTemplate renders the relay_template for a port relay.
// Relocated from charly (P8).
func InitRenderRelayTemplate(def *spec.ResolvedInit, relay spec.RelayPort, candyName string, index int) (string, error) {
	if def.RelayTemplate == "" {
		return "", fmt.Errorf("init system has no relay_template")
	}
	ctx := RelayContext{Port: relay.Port, Transport: relay.Transport, CandyName: candyName, Index: index}
	result, err := buildkit.RenderTemplate("relay", def.RelayTemplate, ctx)
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result, nil
}

// MapToKeyValueSlice deterministically sorts a map into []spec.KeyValue for
// template iteration. Matches the ServiceRenderContext contract. Relocated (P8).
func MapToKeyValueSlice(m map[string]string) []spec.KeyValue {
	if len(m) == 0 {
		return nil
	}
	out := make([]spec.KeyValue, 0, len(m))
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, spec.KeyValue{Key: k, Value: m[k]})
	}
	return out
}

// EmitInitAssembly emits the assembly_template and post_assembly_template RUN steps
// for EACH active init system, and the system_enable_template for the image's RESOLVED
// init system ONLY (img.InitSystem). Relocated from charly (P8). initHasFragments gates
// the assembly step (a fragment-less init contributed no scratch stage to bind-mount
// from).
//
// The enable step is deliberately narrower than the other two: assembly and
// post-assembly are per-init because each active init owns its own fragment stage,
// whereas enabling a distro-shipped unit is the job of the single init that boots the
// image. See the comment on the enable block below for what emitting it per-init broke.
func (g *Generator) EmitInitAssembly(b *strings.Builder, img *buildkit.ResolvedBox, candyOrder []string, activeInits map[string]*spec.ResolvedInit, initHasFragments map[string]bool) error {
	for initName, def := range activeInits {
		// assembly_template bind-mounts from the scratch stage emitted above;
		// skip it when no fragments were contributed (stage was not emitted).
		// system_enable_template and post_assembly_template are independent
		// and still run below.
		if initHasFragments[initName] {
			assembly, err := InitRenderAssemblyTemplate(def)
			if err != nil {
				return fmt.Errorf("rendering assembly for %s: %w", initName, err)
			}
			if assembly != "" {
				b.WriteString(assembly)
				if !strings.HasSuffix(assembly, "\n") {
					b.WriteString("\n")
				}
				b.WriteString("\n")
			}
		}

		// System-level service enablement (e.g., systemctl enable sshd).
		// Collect every use_packaged: entry across the candy chain — these
		// are the distro-shipped units the init system must enable.
		//
		// This runs for the image's RESOLVED init system ONLY (img.InitSystem,
		// from InitConfig.ResolveInitSystem), never for every ACTIVE init.
		// activeInits is a SET: a candy chain routinely contributes fragments
		// for several inits at once, and each one legitimately gets its own
		// fragment scratch stage and assembly step above. Enablement is
		// different in kind — a distro-shipped unit is enabled by the ONE init
		// that actually boots the image, so rendering the shared unit list
		// through every active init emitted one enable command PER init into a
		// single Containerfile: a supervisord container carrying both an openrc
		// and a systemd fragment got `rc-update add` AND `systemctl enable` for
		// the same units, and the build died with `rc-update: command not
		// found` on a base that has neither. Fragments and post-assembly stay
		// per-init; only this block narrows.
		if initName == img.InitSystem {
			var systemUnits []string
			for _, candyName := range candyOrder {
				layer := g.Candies[candyName]
				if layer == nil {
					continue
				}
				for i := range layer.Service() {
					entry := &layer.Service()[i]
					if entry.IsPackaged() && entry.EffectiveScope() == "system" &&
						ServiceEntryAppliesToDistro(entry, img.Distro) {
						systemUnits = append(systemUnits, entry.UsePackaged)
					}
				}
			}
			sysEnable, err := InitRenderSystemEnableTemplate(def, systemUnits)
			if err != nil {
				return fmt.Errorf("rendering system enable for %s: %w", initName, err)
			}
			if sysEnable != "" {
				b.WriteString(sysEnable)
				if !strings.HasSuffix(sysEnable, "\n") {
					b.WriteString("\n")
				}
				b.WriteString("\n")
			}
		}

		// Post-assembly step (e.g., bootc container lint)
		postAssembly, err := InitRenderPostAssemblyTemplate(def)
		if err != nil {
			return fmt.Errorf("rendering post-assembly for %s: %w", initName, err)
		}
		if postAssembly != "" {
			b.WriteString(postAssembly)
			if !strings.HasSuffix(postAssembly, "\n") {
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}
	}
	return nil
}

// EmitInitFragmentStages emits the per-init scratch stages that COPY service
// fragments, relay configs, and detected service files, and returns the per-init
// map of whether any fragment content was contributed (consumed by
// EmitInitAssembly). Relocated from charly (P8); byte-identical.
func (g *Generator) EmitInitFragmentStages(b *strings.Builder, boxName string, img *buildkit.ResolvedBox, candyOrder []string, activeInits map[string]*spec.ResolvedInit) (map[string]bool, error) {
	initHasFragments := map[string]bool{}
	for initName, def := range activeInits {
		initCandyOrder := candyOrder
		if !img.IsExternalBase {
			full := CollectAllBoxCandies(boxName, g.Boxes, g.Candies)
			if len(full) > 0 {
				initCandyOrder = full
			}
		}
		if err := g.GenerateInitFragments(boxName, initName, def, initCandyOrder); err != nil {
			return nil, err
		}

		// Pre-scan the candy chain to decide whether this init has any fragment
		// content. If not, skip both the scratch stage emission and the
		// assembly_template RUN (see EmitInitAssembly).
		hasFragments := false
		for _, candyName := range initCandyOrder {
			layer := g.Candies[candyName]
			if layer == nil {
				continue
			}
			if def.Model == "fragment_assembly" && layer.HasInit(initName) {
				hasFragments = true
				break
			}
			if InitHasRelayTemplate(def) && len(layer.RelayPorts()) > 0 {
				hasFragments = true
				break
			}
			if def.Model == "file_copy" && len(initUnitFiles(def, layer)) > 0 {
				hasFragments = true
				break
			}
		}
		initHasFragments[initName] = hasFragments
		if !hasFragments {
			continue
		}

		// Emit scratch stage with COPY lines for fragments
		fmt.Fprintf(b, "FROM scratch AS %s\n", def.StageName)
		if def.StageHeaderCopy != "" {
			headerCopy, err := g.RewriteHeaderCopyForRemote(def.StageHeaderCopy)
			if err != nil {
				return nil, err
			}
			b.WriteString(headerCopy + "\n")
		}
		for i, candyName := range initCandyOrder {
			layer := g.Candies[candyName]
			// Service content fragments (fragment_assembly model)
			if def.Model == "fragment_assembly" && layer.HasInit(initName) {
				// Use the SHORT name (not the map key) — a remote candy's key is
				// a slashed github ref that would create bogus nested dirs.
				fileName := fmt.Sprintf("%02d-%s.conf", i+1, layer.GetName())
				copyLine, err := InitRenderStageFragmentCopy(def, boxName, fileName)
				if err != nil {
					return nil, fmt.Errorf("rendering stage fragment copy for %s/%s: %w", initName, candyName, err)
				}
				b.WriteString(copyLine + "\n")
			}
			// Relay fragments
			if InitHasRelayTemplate(def) && len(layer.RelayPorts()) > 0 {
				for _, relay := range layer.RelayPorts() {
					confName := relayFragmentName(i+1, relay)
					copyLine, err := InitRenderStageFragmentCopy(def, boxName, confName)
					if err != nil {
						return nil, fmt.Errorf("rendering relay copy for %s/%s port %d/%s: %w", initName, candyName, relay.Port, relay.Transport, err)
					}
					b.WriteString(copyLine + "\n")
				}
			}
			// File copy model: copy detected service files
			if unitFiles := initUnitFiles(def, layer); def.Model == "file_copy" && len(unitFiles) > 0 {
				for _, svcPath := range unitFiles {
					svcName := filepath.Base(svcPath)
					copyLine, err := InitRenderStageFragmentCopy(def, boxName, svcName)
					if err != nil {
						return nil, fmt.Errorf("rendering service file copy for %s/%s: %w", initName, candyName, err)
					}
					b.WriteString(copyLine + "\n")
				}
			}
		}
		b.WriteString("\n")
	}
	return initHasFragments, nil
}

// GenerateInitFragments writes init system config fragments to
// .build/<image>/<fragmentDir>/. Schema-driven: iterates each candy's service:
// list and renders every entry that binds to this init via per-entry routing
// (use_packaged → systemd; custom exec → any init with a service_template).
// Relocated from charly (P8); byte-identical. The service render itself crosses
// to candy/plugin-init via the RenderService seam.
//
//nolint:gocyclo // three peer def.Model-selected render arms (fragment_assembly concat with per-distro and packaged/custom entry filters, relay emission, file_copy globbing) inside one per-candy loop; they share only fragDir/layer, so no cohesive sub-function to lift.
func (g *Generator) GenerateInitFragments(boxName, initName string, def *spec.ResolvedInit, candyOrder []string) error {
	fragDir := filepath.Join(g.BuildDir, boxName, def.FragmentDir)
	if err := os.MkdirAll(fragDir, 0755); err != nil {
		return err
	}
	img := g.Boxes[boxName]

	for i, candyName := range candyOrder {
		layer := g.Candies[candyName]
		if layer == nil {
			// A candy in the order that is not in the layers map contributes no
			// services — skip it rather than panic (a deploy's candyOrder can
			// include an add_candy the build's layers map does not carry).
			continue
		}
		idx := i + 1

		if def.Model == "fragment_assembly" {
			// Concatenate every service entry in this candy that binds to this init
			// into ONE fragment file per candy, matching the Containerfile's
			// stage_fragment_copy naming convention (NN-<candy>.conf).
			var candyBuf strings.Builder
			for j := range layer.Service() {
				entry := &layer.Service()[j]
				// Per-distro filter: skip entries whose distro: list excludes
				// this box's distro (the modular virtqemud/virtnetworkd vs
				// monolithic libvirtd split — see ServiceEntryAppliesToDistro).
				if img != nil && !ServiceEntryAppliesToDistro(entry, img.Distro) {
					continue
				}
				// Per-entry routing: only render entries this init can handle.
				if entry.IsPackaged() {
					if def.ServiceSchema == nil || !def.ServiceSchema.SupportsPackaged {
						continue
					}
				} else {
					if def.ServiceSchema == nil || def.ServiceSchema.ServiceTemplate == "" {
						continue
					}
				}
				// ONLY the fields BuildServiceRenderContext does not derive from the
				// entry itself. It runs inside RenderService and overwrites every
				// entry-derived field, so seeding them here was dead — except for
				// After/Before, which it APPENDS: pre-seeding those double-listed
				// every ordering directive on a systemd render.
				//
				// The fields that actually belong here are the ones it cannot know,
				// and they were the ones missing: without Home the home-expansion
				// pass is skipped entirely, so `%(ENV_HOME)s` / `~` / `$HOME` in an
				// exec or env value reach a systemd unit verbatim (supervisord
				// expands `%(ENV_HOME)s` natively, which is why this stayed hidden),
				// and without the unit dirs a scope: user unit has nowhere to land.
				// Mirrors compile_service_steps.go's deploy-time context exactly.
				ctx := fragmentRenderContext(candyName, img)
				rendered, err := g.RenderService(entry, def, ctx)
				if err != nil {
					return fmt.Errorf("rendering service %s/%s/%s: %w", initName, candyName, entry.Name, err)
				}
				content := rendered.UnitText
				if content == "" {
					content = rendered.DropinText
				}
				if content == "" {
					continue
				}
				if candyBuf.Len() > 0 && !strings.HasSuffix(candyBuf.String(), "\n\n") {
					if !strings.HasSuffix(candyBuf.String(), "\n") {
						candyBuf.WriteString("\n")
					}
					candyBuf.WriteString("\n")
				}
				candyBuf.WriteString(content)
				if !strings.HasSuffix(content, "\n") {
					candyBuf.WriteString("\n")
				}
			}
			if candyBuf.Len() > 0 {
				// Short name, not the slashed remote map key (see scratch-stage note).
				fragFile := filepath.Join(fragDir, fmt.Sprintf("%02d-%s.conf", idx, layer.GetName()))
				if err := kit.AtomicWriteFile(fragFile, []byte(candyBuf.String()), 0644); err != nil {
					return err
				}
			}
		}

		// Port relay fragments (unchanged — use candy position in filename to
		// match Containerfile's stage_fragment_copy naming).
		if InitHasRelayTemplate(def) && len(layer.RelayPorts()) > 0 {
			for _, relay := range layer.RelayPorts() {
				content, err := InitRenderRelayTemplate(def, relay, candyName, idx)
				if err != nil {
					return fmt.Errorf("rendering relay for %s/%s port %d/%s: %w", initName, candyName, relay.Port, relay.Transport, err)
				}
				confName := relayFragmentName(idx, relay)
				fragFile := filepath.Join(fragDir, confName)
				if err := kit.AtomicWriteFile(fragFile, []byte(content), 0644); err != nil {
					return err
				}
			}
		}

		// File copy model: copy detected service files (systemd *.service globs).
		if def.Model == "file_copy" {
			for _, svcPath := range initUnitFiles(def, layer) {
				content, err := os.ReadFile(svcPath)
				if err != nil {
					return fmt.Errorf("reading service file %s: %w", svcPath, err)
				}
				destFile := filepath.Join(fragDir, filepath.Base(svcPath))
				if err := kit.AtomicWriteFile(destFile, content, 0644); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
