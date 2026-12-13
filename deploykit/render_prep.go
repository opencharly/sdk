package deploykit

import (
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// render_prep.go — the HOST-SIDE render-prep pass (#67 render-DRIVE move, relocated
// from charly/render_prep.go + charly/render_baked_metadata.go in K3-U3). Fills the
// build-render caches on *ResolvedBox by reading the scanned candy set (spec.CandyReader)
// + Config/InitConfig — the EXACT computations generateContainerfile previously inlined.
// The host (charly's toDeploykit) constructs a Generator carrying Config/InitConfig/Boxes/
// Candies/Dir and drives RenderPrepAll before the resolved-project envelope is projected;
// the projector copies the filled caches into the envelope (ResolvedBoxView.BakedMetadata/
// RenderCandyOrder/InitSystem/InitDef/ActiveInits/Caps). The plugin-build render Generator
// (NewRenderGeneratorFromProject) never runs this pass — it reads the pre-computed caches.

// RenderPrepBox fills the build-render caches on g.Boxes[boxName] by reading the
// live graph. Returns the first error (caps missing etc.).
func (g *Generator) RenderPrepBox(boxName string) error {
	img := g.Boxes[boxName]
	if img == nil {
		return fmt.Errorf("render-prep: box %q not found", boxName)
	}

	// 1. parentCandies (for GlobalOrderForBox).
	var parentCandies map[string]bool
	if !img.IsExternalBase {
		var err error
		parentCandies, err = CandyProvidedByBox(img.Base, g.Boxes, g.Candies)
		if err != nil {
			return err
		}
	}

	// 2. candyOrder — the per-box cache-optimal candy order.
	candyOrder, err := g.GlobalOrderForBox(img.Candy, parentCandies)
	if err != nil {
		return err
	}
	img.RenderCandyOrder = candyOrder

	// 3. caps — the candy-contributed capability surface.
	caps, capsErr := buildkit.AggregateCandyCapabilities(g.Candies, candyOrder)
	if capsErr != nil {
		return capsErr
	}
	img.CandyCaps = caps
	if missing := buildkit.CheckRequiredCapabilities(g.Candies, candyOrder, caps); len(missing) > 0 {
		return buildkit.CandyCapabilitiesError(g.Candies, candyOrder, missing)
	}

	// 4. activeInits — the active init systems for this composition.
	if g.InitConfig != nil {
		img.ActiveInits = g.InitConfig.ActiveInit(g.Candies, candyOrder)
	}

	// 5. initSystem + initDef — the resolved init system name + definition.
	if g.InitConfig != nil {
		img.InitSystem, img.InitDef = g.InitConfig.ResolveInitSystem(
			g.Candies, candyOrder, AuthoredInit(g.Config, boxName))
	}

	// 6. BakedMetadata — the fully-baked OCI-label wire set.
	meta, err := g.buildBakedMetadata(boxName, candyOrder)
	if err != nil {
		return fmt.Errorf("render-prep %s: %w", boxName, err)
	}
	img.BakedMetadata = meta

	// 7. OwnedContent — what every content kind's nodes contribute to this box (ops.OpContent): the
	// files the render installs under the image user's home, and the labels baked beside the rest.
	// Resolved here because only render-prep holds the live *Config graph (owned_content.go).
	content, err := g.compileOwnedContent(boxName, img)
	if err != nil {
		return fmt.Errorf("render-prep %s: %w", boxName, err)
	}
	img.OwnedContent = content.files
	meta.Contributed = content.labels

	return nil
}

// capabilityInitDef is the ONE projection of the RESOLVED init contract onto the
// deploy-relevant label subset (ai.opencharly.init_def). Extracted from the inline
// literal so the mapping has a named, testable home: dropping one field here is
// invisible at build time and degrades every deploy consumer to the nil contract.
//
// The container-venue runtime contract rides this SAME label. It is what lets a
// deploy emit systemd mode + the stop signal from the IMAGE instead of switching
// on an init-system name, and what keeps an overlay from restoring a non-root
// USER over a root-required init.
func capabilityInitDef(def *spec.ResolvedInit) *spec.CapabilityInitDef {
	if def == nil {
		return nil
	}
	return &spec.CapabilityInitDef{
		Entrypoint:         def.Entrypoint,
		FallbackEntrypoint: def.FallbackEntrypoint,
		RequiresRoot:       def.RequiresRoot,
		SystemdMode:        def.SystemdMode,
		StopSignal:         def.StopSignal,
		ManagementTool:     def.ManagementTool,
		ManagementCommands: def.ManagementCommands,
	}
}

// RenderPrepAll runs RenderPrepBox for every box in the generator's box set.
// Called by the host build-prep seam before projecting the envelope.
func (g *Generator) RenderPrepAll() error {
	for name := range g.Boxes {
		if err := g.RenderPrepBox(name); err != nil {
			return fmt.Errorf("render-prep %s: %w", name, err)
		}
	}
	return nil
}

// buildBakedMetadata runs the OCI-label data-gathering for boxName into a *spec.BakedLabelSet
// (the BUILD-side wire-form carrier). candyOrder is the render candy order (g.GlobalOrderForBox result)
// — it must equal the order the deploykit render iterates so the per-candy-ordered label lists
// (services, secrets, routes, env) are byte-identical. The candy-declared arbitrary OCI labels
// (caps.OCILabels) and the bootc flag (caps.PreserveUser) ride this struct (the formatter emits them);
// the two render-gating booleans (PreserveUser/NeedsRootAfterInit) ride img.CandyCaps separately via the
// #AggregatedCandyCapsView for generateContainerfile's final-USER directive.
//
// It cannot fail: every collector here reads the resolved graph. The one label whose source can be
// missing — a composed skill's body — is no longer gathered here: kind:skill contributes it as owned
// content (RenderPrepBox step 7, owned_content.go), where a missing body is that kind's diagnostic.
//
//nolint:gocyclo // linear OCI-label gather -- one branch per label field; no shared abstraction across the ~40 independent labels.
func (g *Generator) buildBakedMetadata(boxName string, candyOrder []string) (*spec.BakedLabelSet, error) {
	img := g.Boxes[boxName]
	meta := &spec.BakedLabelSet{}

	// Always-present scalars (the formatter emits them unconditionally). The
	// ai.opencharly.version label is dropped (schema-versioning removal cutover).
	// ai.opencharly.box carries the box's LEAF name — the same identifier the image ref is built
	// from (buildkit.ResolveBox descends into the namespace and names FullTag `<registry>/<leaf>`),
	// NOT this map key, which for an imported box is namespace-qualified (`fedora.fedora-nonfree`).
	// The label and the ref name MUST agree: every consumer keys the two together — the local-image
	// resolver's label family (spec/container.ResolveLocalImage) and `charly clean`'s retention
	// groups. When they disagreed, a namespaced build was invisible to a resolve of its own ref
	// name and an older bare-labelled image won, so `charly check box <box>` certified a stale
	// artifact and passed.
	meta.Box = spec.LeafName(boxName)
	meta.UID = img.UID
	meta.GID = img.GID
	meta.User = img.User
	meta.Home = img.Home

	// Conditional scalars (the formatter omits them when empty).
	meta.Registry = img.Registry
	if img.CandyCaps != nil && img.CandyCaps.PreserveUser {
		meta.Bootc = true
	}
	// Candy-contributed arbitrary OCI labels (capabilities.oci_labels, e.g. the bootc-config
	// dev.containers.bootc=true). Emitted sorted by the formatter so Containerfile diffs stay stable.
	if img.CandyCaps != nil && len(img.CandyCaps.OCILabels) > 0 {
		meta.OCILabels = img.CandyCaps.OCILabels
	}
	meta.Network = img.Network

	// Platform identity + builder-pool coordination.
	meta.Distro = img.Distro
	meta.BuildFormat = img.BuildFormats
	meta.Builder = map[string]string(img.Builder)
	meta.Build = img.BuilderCapabilities

	// Endpoints (CollectBoxEndpoints): the box's definition only; publishing is a deployment's.
	endpoints, err := CollectBoxEndpoints(g.Config, g.Candies, boxName)
	if IsEndpointConflict(err) {
		return nil, err
	}
	meta.Endpoint = endpoints
	profiles := map[string]spec.TerminalProfile{}
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		for name, profile := range layer.TerminalProfiles() {
			profiles[name] = profile
		}
	}
	if len(profiles) > 0 {
		meta.TerminalProfiles = profiles
	}

	// Volumes: short form names (without charly-<image>- prefix). The wire form is
	// LabelVolumeEntry{Name, Path} (the ai.opencharly.volume label shape), NOT the deploy-side
	// VolumeMount{VolumeName, ContainerPath} — the formatter emits the wire form byte-for-byte.
	volumes, _ := CollectBoxVolume(g.Config, g.Candies, boxName, img.Home, nil)
	meta.Volume = bakedLabelVolume(volumes, boxName)

	// Aliases: collected from candies + image-level config.
	aliases, _ := CollectBoxAlias(g.Config, g.Candies, boxName)
	meta.Alias = collectedAliasesToLabel(aliases)

	// Security: collected from candies + image config.
	meta.Security = CollectSecurity(g.Config, g.Candies, boxName)

	// Image-level env vars (namespace-aware entry — boxName may be qualified).
	_, _, imgCfg, _ := BoxOwner(g.Config, boxName)
	meta.Env = imgCfg.Env

	// Hooks.
	meta.Hook = CollectHooks(g.Config, g.Candies, boxName)

	// Description: three-section plan-shaped self-description.
	meta.Description = CollectDescriptions(g.Config, g.Candies, boxName)

	// Shell-init manifest.
	meta.Shell = CollectShell(g.Config, g.Candies, boxName)

	// Init system label: active init system name + per-init service list.
	if g.InitConfig != nil {
		labelInitSystem, labelInitDef := g.InitConfig.ResolveInitSystem(
			g.Candies, candyOrder, AuthoredInit(g.Config, boxName))
		if labelInitSystem != "" && labelInitDef != nil {
			meta.Init = labelInitSystem
			meta.InitDef = capabilityInitDef(labelInitDef)
			// Per-init service-name list (legacy candy-name summary).
			var serviceNames []string
			for _, candyName := range candyOrder {
				layer := g.Candies[candyName]
				if layer.HasInit(labelInitSystem) {
					serviceNames = append(serviceNames, candyName)
				}
			}
			meta.ServiceNames = serviceNames
			meta.InitLabelKey = labelInitDef.LabelKey
			// Structured per-entry service spec.
			var capServices []spec.CapabilityService
			for _, candyName := range candyOrder {
				layer := g.Candies[candyName]
				for i := range layer.Service() {
					e := &layer.Service()[i]
					capServices = append(capServices, spec.CapabilityService{
						Name:             e.Name,
						Scope:            e.EffectiveScope(),
						Enable:           e.Enable,
						UsePackaged:      e.UsePackaged,
						Exec:             e.Exec,
						Env:              e.Env,
						Restart:          e.Restart,
						WorkingDirectory: e.WorkingDirectory,
						User:             e.User,
						After:            e.After,
						Before:           e.Before,
						Stdout:           e.Stdout,
						StopTimeout:      e.StopTimeout,
						Kind:             e.Kind,
						Events:           e.Events,
						AutoStart:        e.AutoStart,
						StartRetries:     e.StartRetries,
						StartSec:         e.StartSecs,
						StopSignal:       e.StopSignal,
						ExitCode:         e.ExitCode,
						Priority:         e.Priority,
						Init:             labelInitSystem,
						Candy:            candyName,
					})
				}
			}
			meta.Service = capServices
		}
	}

	// Port relay: collected from candies.
	var portRelay []spec.RelayPort
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		portRelay = append(portRelay, layer.RelayPorts()...)
	}
	meta.PortRelay = portRelay

	// Secrets: collected from candies (metadata only, no values). Dedup by name+env.
	var labelSecrets []spec.LabelSecretEntry
	secretSeen := make(map[string]bool)
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		for _, s := range layer.Secret() {
			key := s.Name + ":" + s.Env
			if secretSeen[key] {
				continue
			}
			secretSeen[key] = true
			target := s.Target
			if target == "" {
				target = "/run/secrets/" + s.Name
			}
			labelSecrets = append(labelSecrets, spec.LabelSecretEntry{Name: s.Name, Target: target, Env: s.Env})
		}
	}
	meta.Secret = labelSecrets

	// Env provides.
	envProvides := make(map[string]string)
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		if layer.HasEnvProvides() {
			maps.Copy(envProvides, layer.EnvProvides())
		}
	}
	if len(envProvides) > 0 {
		meta.EnvProvide = envProvides
	}

	// Env requires / accepts.
	meta.EnvRequire = sortedEnvDepsFromCandies(g.Candies, candyOrder, func(l spec.CandyReader) ([]spec.EnvDependency, bool) {
		if l.HasEnvRequires() {
			return l.EnvRequire(), true
		}
		return nil, false
	})
	meta.EnvAccept = sortedEnvDepsFromCandies(g.Candies, candyOrder, func(l spec.CandyReader) ([]spec.EnvDependency, bool) {
		if l.HasEnvAccepts() {
			return l.EnvAccept(), true
		}
		return nil, false
	})
	meta.SecretRequire = sortedEnvDepsFromCandies(g.Candies, candyOrder, func(l spec.CandyReader) ([]spec.EnvDependency, bool) {
		if l.HasSecretRequires() {
			return l.SecretRequire(), true
		}
		return nil, false
	})
	meta.SecretAccept = sortedEnvDepsFromCandies(g.Candies, candyOrder, func(l spec.CandyReader) ([]spec.EnvDependency, bool) {
		if l.HasSecretAccepts() {
			return l.SecretAccept(), true
		}
		return nil, false
	})

	// MCP provides (dedup by name, sorted).
	mcpProvidesMap := make(map[string]spec.MCPServerYAML)
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		if layer.HasMCPProvides() {
			for _, mcp := range layer.MCPProvide() {
				mcpProvidesMap[mcp.Name] = mcp
			}
		}
	}
	if len(mcpProvidesMap) > 0 {
		names := make([]string, 0, len(mcpProvidesMap))
		for name := range mcpProvidesMap {
			names = append(names, name)
		}
		kit.SortStrings(names)
		mcpProvides := make([]spec.MCPServerYAML, 0, len(names))
		for _, name := range names {
			mcpProvides = append(mcpProvides, mcpProvidesMap[name])
		}
		meta.MCPProvide = mcpProvides
	}

	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		if layer.HasAgentProvides() {
			meta.AgentProvide = append(meta.AgentProvide, layer.AgentProvide()...)
		}
	}

	// MCP requires / accepts.
	meta.MCPRequire = sortedEnvDepsFromCandies(g.Candies, candyOrder, func(l spec.CandyReader) ([]spec.EnvDependency, bool) {
		if l.HasMCPRequires() {
			return l.MCPRequire(), true
		}
		return nil, false
	})
	meta.MCPAccept = sortedEnvDepsFromCandies(g.Candies, candyOrder, func(l spec.CandyReader) ([]spec.EnvDependency, bool) {
		if l.HasMCPAccepts() {
			return l.MCPAccept(), true
		}
		return nil, false
	})

	// Routes: collected from candies.
	var routes []spec.LabelRouteEntry
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		if layer.HasRoute() {
			rc, err := layer.Route()
			if err == nil && rc != nil {
				port, _ := strconv.Atoi(rc.Port)
				routes = append(routes, spec.LabelRouteEntry{Host: rc.Host, Port: port})
			}
		}
	}
	meta.Route = routes

	// Candy env vars: merged from all candies + builder runtime contributions.
	var envConfigs []*kit.EnvConfig
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		if env, _ := layer.EnvConfig(); env != nil {
			envConfigs = append(envConfigs, env)
		}
	}
	envConfigs = append(envConfigs, g.CollectBuilderRuntimeEnv(candyOrder, img)...)
	if len(envConfigs) > 0 {
		merged := kit.MergeEnvConfigs(envConfigs)
		if len(merged.Vars) > 0 {
			meta.EnvCandy = merged.Vars
		}
		meta.PathAppend = merged.PathAppend
	}

	// Status + info: worst-of status + first-line info parts.
	effectiveStatus := buildkit.StatusWorking
	var infoParts []string
	if img.Info != "" {
		infoParts = append(infoParts, img.Info)
	}
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		cs := buildkit.CandyStatus(layer)
		effectiveStatus = buildkit.WorstStatus(effectiveStatus, cs)
		if li := DescriptionInfo(layer.GetDescription()); li != "" && cs != "working" {
			infoParts = append(infoParts, candyName+": "+li)
		}
	}
	meta.Status = buildkit.ResolveStatus(effectiveStatus)
	meta.CheckLevel = kit.ResolveCheckLevel(img.CheckLevel)
	if len(infoParts) > 0 {
		meta.Info = strings.ReplaceAll(strings.Join(infoParts, "; "), "\n", " ")
	}

	// Candy versions.
	candyVersions := make(map[string]string)
	for _, candyName := range candyOrder {
		layer := g.Candies[candyName]
		if v := layer.GetVersion(); v != "" {
			candyVersions[candyName] = v
		}
	}
	meta.CandyVersion = candyVersions

	// Data entries: staging paths for deploy-time provisioning (full image-chain walk).
	meta.DataEntries = g.collectChainDataEntries(boxName)

	// Data image flag.
	if imgCfg.DataImage {
		meta.DataImage = true
	}

	// The stack's declared need (D-HW-1, D-CAP-6): the box's, unioned with each candy IN THIS
	// IMAGE'S ORDER, read from the scanned view the CandyModel wraps. The order is the image's
	// own stack, never every candy the project defines. The union is this caller's to compute;
	// the grant resolves any conflict. Start from a COPY: the box's Need is shared resolved
	// state, never mutated.
	need := cloneNeed(img.Need)
	for _, name := range candyOrder {
		model, ok := g.Candies[name]
		if !ok {
			return nil, fmt.Errorf("candy %q in the render order is not in the scanned set, so its declared need cannot be read", name)
		}
		_, view, ok := RawCandyPair(model)
		if !ok {
			return nil, fmt.Errorf("candy %q: its CandyReader exposes no raw view, so its declared need cannot be read", name)
		}
		need = unionNeed(need, view.Need)
	}
	meta.Need = need

	return meta, nil
}

// collectChainDataEntries walks the full image chain collecting data entries from candies in
// parent/intermediate images.
//
// It walks via the SHARED BoxCandyChain, exactly like its sibling chain collectors
// (CollectBoxVolume / CollectBoxEndpoints / CollectDescriptions / CollectHooks / CollectShell, and
// the owned-content request). It previously hand-rolled that identical walk — `for { imgDef :=
// cfg.BoxConfig(current); …; current = imgDef.Base }` — which is the duplicate BoxCandyChain
// exists to replace (R3), and carrying a private copy is what let it keep the namespace-unaware
// entry after every other collector was fixed: `BoxConfig(current)` missed on a qualified boxName
// exactly as `BoxConfig(boxName)` did elsewhere, so an imported box emitted NO ai.opencharly.data
// entries. Reusing the shared walk fixes the namespace entry, removes the duplicate, and inherits
// its cycle guard (the hand-rolled loop had none, so a base cycle spun forever).
//
// Dedupe is unchanged: BoxCandyChain already de-duplicates candy keys first-occurrence-wins across
// the whole chain, which is what the local seenDataCandies set did.
func (g *Generator) collectChainDataEntries(boxName string) []spec.LabelDataEntry {
	var dataEntries []spec.LabelDataEntry
	candyNames, _ := BoxCandyChain(g.Config, g.Candies, boxName)
	for _, candyName := range candyNames {
		layer, ok := g.Candies[candyName]
		if !ok || !layer.HasData() {
			continue
		}
		for _, d := range layer.Data() {
			staging := "/data/" + d.Volume + "/"
			if d.Dest != "" {
				staging += d.Dest
				if !strings.HasSuffix(staging, "/") {
					staging += "/"
				}
			}
			dataEntries = append(dataEntries, spec.LabelDataEntry{Volume: d.Volume, Staging: staging, Candy: candyName, Dest: d.Dest})
		}
	}
	return dataEntries
}

// collectedAliasesToLabel converts the CollectBoxAlias result to the label sub-shape.
func collectedAliasesToLabel(aliases []spec.CollectedAlias) []spec.CollectedAlias {
	if len(aliases) == 0 {
		return nil
	}
	out := make([]spec.CollectedAlias, len(aliases))
	copy(out, aliases)
	return out
}

// sortedEnvDepsFromCandies collects per-candy env-dependency lists (dedup by name, last wins) and
// returns them sorted.
func sortedEnvDepsFromCandies(layers map[string]spec.CandyReader, candyOrder []string, pick func(spec.CandyReader) ([]spec.EnvDependency, bool)) []spec.EnvDependency {
	m := make(map[string]spec.EnvDependency)
	for _, candyName := range candyOrder {
		layer := layers[candyName]
		if deps, ok := pick(layer); ok {
			for _, dep := range deps {
				m[dep.Name] = dep
			}
		}
	}
	if len(m) == 0 {
		return nil
	}
	return sortedEnvDeps(m)
}

// sortedEnvDeps returns a deterministic slice from a name-keyed map, sorted by Name.
func sortedEnvDeps(m map[string]spec.EnvDependency) []spec.EnvDependency {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]spec.EnvDependency, 0, len(m))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out
}
