package deploykit

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// deploy_derive.go — what follows from the values of a deployment: its container name, what it
// publishes, and the environment it gets. DeployedContainerNames and GlobalEnvForImage take the
// DeployConfig as an argument and are no methods of it, because they need sdk/kit, and spec, which
// owns the type, cannot import that.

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

// DeploymentPublish is what a deployment publishes (D-PUB-1): its authored `publish:` with the
// CLI's `--publish` layer over it per entry (D-DEF-3 layer 1). An empty map publishes nothing;
// "publish every provided endpoint" is the entry default `publish: {default: {}}`, which charly's
// linker expands over the declared endpoints before the plugin sees the node (D-DEF-6), so the
// map this function receives already carries them.
func DeploymentPublish(authored, cli map[string]spec.Publication) map[string]spec.Publication {
	out := make(map[string]spec.Publication, len(authored)+len(cli))
	for name, p := range authored {
		out[name] = p
	}
	for name, p := range cli {
		out[name] = p
	}
	return out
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
