package deploykit

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// deploy_derive.go — DeployConfig-derived facts (container names, held publications).
// SPIKE (value-type relocation, #55 cluster 2): these were DeployConfig METHODS
// before DeployConfig relocated to spec.DeployConfig — demoted to free functions
// here (receiver → first parameter) because each reaches sdk/kit
// (ContainerNameInstance/ResolvePublications), which spec can never import
// (the method-set cycle the spike flagged). Call sites change from
// `dc.DeployedContainerNames()` to `deploykit.DeployedContainerNames(dc)`.

// DeployedContainerNames returns the sorted, de-duplicated container names for
// every deploy entry.
func DeployedContainerNames(dc *DeployConfig) []string {
	if dc == nil {
		return nil
	}
	var names []string
	seen := map[string]bool{}
	for key := range dc.Deploy {
		img, inst := ParseDeployKey(key)
		name := kit.ContainerNameInstance(img, inst)
		if !seen[name] {
			names = append(names, name)
			seen[name] = true
		}
	}
	sort.Strings(names)
	return names
}

// HeldPublications returns the host ports other deployments' realized publications hold (each
// with its holder, for D-PUB-2's refusal) and the subset that are pinned or derived — the
// defaults an `auto` lease never takes (D-PUB-3). It reads state only: the publication record
// every deployment carries, whatever its kind.
func HeldPublications(dc *DeployConfig, excludeKey string) (held map[int]string, reserved map[int]bool) {
	held, reserved = map[int]string{}, map[int]bool{}
	if dc == nil {
		return held, reserved
	}
	for key, entry := range dc.Deploy {
		if key == excludeKey {
			continue
		}
		for _, rec := range entry.Publication {
			held[rec.Port] = key
			if rec.Mode != "auto" {
				reserved[rec.Port] = true
			}
		}
	}
	return held, reserved
}

// DeploymentPublish is what a deployment publishes (D-PUB-1), for every kind: its authored
// `publish:` with the CLI's `--publish` layer over it per entry (D-DEF-3 layer 1). INTERIM, until
// the D-DEF `default:` wave lands (opencharly/plugin-deploy-pod#136): a deployment that names no
// publication publishes every endpoint it provides with a derived port — the behaviour every
// existing deployment relies on, and what DESIGN spells `publish: {default: {}}` (D-DEF-6).
func DeploymentPublish(authored, cli map[string]spec.Publication, endpoints map[string]spec.Endpoint) map[string]spec.Publication {
	out := map[string]spec.Publication{}
	if len(authored) == 0 && len(cli) == 0 {
		for name := range endpoints {
			out[name] = spec.Publication{Address: "127.0.0.1"}
		}
		return out
	}
	for name, p := range authored {
		out[name] = p
	}
	for name, p := range cli {
		out[name] = p
	}
	return out
}

// ResolveDeployPublications is the ONE way a deploy plugin realizes a deployment's publications
// (D-PUB-1..3): its `publish:` over the endpoints its box provides, leased from the local
// document's port_range against every other deployment's state, reusing its own prior record.
func ResolveDeployPublications(dc *DeployConfig, key string, publish map[string]spec.Publication, endpoints map[string]spec.Endpoint) (map[string]spec.PublicationRecord, error) {
	if len(publish) == 0 {
		return nil, nil
	}
	// The local document's port_range, or DESIGN's default where it sets none (D-PUB-3).
	portRange := dc.EffectivePortRange()
	if err := portRange.Validate(); err != nil {
		return nil, err
	}
	held, reserved := HeldPublications(dc, key)
	var prior map[string]spec.PublicationRecord
	if entry, ok := dc.LookupKey(key); ok {
		prior = entry.Publication
	}
	return kit.ResolvePublications(kit.PublishInput{
		Identity:  key,
		Publish:   publish,
		Endpoints: endpoints,
		Prior:     prior,
		Range:     portRange,
		Held:      held,
		Reserved:  reserved,
		Free:      kit.FreeTCP,
	})
}

// PodAwareEnvProvides rewrites same-deploy env values to localhost and dedups
// cross-deploy entries by name (local wins).
func PodAwareEnvProvides(entries []spec.EnvProvideEntry, consumerKey, ctrName string) []spec.EnvProvideEntry {
	var result []spec.EnvProvideEntry
	seen := map[string]bool{}
	for _, e := range entries {
		if e.Source == consumerKey {
			local := e
			local.Value = strings.ReplaceAll(e.Value, ctrName, "localhost")
			result = append(result, local)
			seen[e.Name] = true
		}
	}
	for _, e := range entries {
		if e.Source != consumerKey && !seen[e.Name] {
			result = append(result, e)
		}
	}
	return result
}

// GlobalEnvForImage builds the env-var injection list for a consumer container
// from the deploy state's env + MCP provides, filtered by the consumer's accepts.
func GlobalEnvForImage(dc *DeployConfig, consumerKey, ctrName string, acceptedEnv map[string]bool) []string {
	if dc == nil || dc.Provides == nil {
		return nil
	}
	var result []string
	for _, entry := range PodAwareEnvProvides(dc.Provides.Env, consumerKey, ctrName) {
		if acceptedEnv == nil || acceptedEnv[entry.Name] {
			result = AppendOrReplaceEnv(result, entry.Name+"="+entry.Value)
		}
	}
	if len(dc.Provides.MCP) > 0 {
		mcpEntries := spec.PodAwareMCPProvides(dc.Provides.MCP, consumerKey, ctrName)
		if len(mcpEntries) > 0 {
			mcpJSON, _ := json.Marshal(mcpEntries)
			result = append(result, "CHARLY_MCP_SERVERS="+string(mcpJSON))
		}
	}
	return result
}
