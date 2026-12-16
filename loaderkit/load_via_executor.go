package loaderkit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
)

// load_via_executor.go — the ONE shared, placement-invariant "run the whole project loader
// PLUGIN-SIDE over the reverse channel" helper. It is the executor-backed loaderkit.LoaderExecutor
// witness THREE plugin candies (candy/plugin-fleet, candy/plugin-build, candy/plugin-vm) each
// carried a private near-identical copy of (a `<pkg>LoaderExecutor` struct + a
// `LoadUnified(dir, LoadSeamsFromExecutor(...))` call) — hoisted here (K3-W2, task #13) and all
// three now call LoadUnifiedViaExecutor directly, their private copies deleted (R3, zero remaining
// duplicates). candy/plugin-loader is a DIFFERENT thing entirely — it is the HOST-CONSUMED
// spec.DocParser/spec.ProjectWalker PROVIDER (the loader mechanism itself, resolved by charly core),
// never a LoaderExecutor consumer over the reverse channel; it carried no copy of this pattern. Same
// R3 consolidation pattern as the former deploykit.LoadDeployConfigViaSeam host round-trip (retired
// by the deploy_config_executor.go helpers in this package), blessed by the charly#176 round-1
// pr-validator: "an sdk kit is EXACTLY the mechanism this project uses to share code across plugin
// module boundaries."
//
// Core resolves the project: the plugin asks the `project` host row (sdk.Executor.Project) for the
// merged project, and the two capability validators self-serve plugin-side over the same-package
// Resolve*ViaExecutor callbacks. Pure
// consolidation — byte-identical to the per-candy copies (same seam kinds, same nil/degradation
// contract). candy/plugin-deploy-pod's deploy-key→box project fallback and candy/plugin-box (K3-W2)
// use this helper too.

// LoadUnifiedViaExecutor asks core for the `project` host row (D-PROTO-13): core resolves the
// project for the given identity and answers the merged #Resolved value, the SAME resolved project
// the compiled-in host loader produces. dir is the project identity core resolves (a plugin obtains
// it from its call, or passes the deployment's project ref).
func LoadUnifiedViaExecutor(ctx context.Context, ex *sdk.Executor, dir string) (*spec.UnifiedFile, bool, error) {
	if ex == nil {
		return nil, false, fmt.Errorf("load unified via executor: no host reverse channel (command not compiled-in?)")
	}
	resolved, err := ex.Project(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	if resolved.Value == nil {
		return nil, false, nil
	}
	body, err := json.Marshal(resolved.Value)
	if err != nil {
		return nil, false, fmt.Errorf("project: encode resolved value: %w", err)
	}
	var uf spec.UnifiedFile
	if err := UnmarshalMaterialized(body, &uf); err != nil {
		return nil, false, fmt.Errorf("project: decode resolved project: %w", err)
	}
	return &uf, true, nil
}

// ResolveMergedTreeViaExecutor is THE executor-driven merged deploy-node tree resolver: the merged
// project+operator deploy-node tree, ready for dotted-path traversal. It is the SOLE merged-tree read
// for both a genuine out-of-module plugin (over its reverse channel) AND charly-core's own host check
// seams (plugin_loader.go's resolveMergedDeployTree wraps it over an in-proc executor) — the #55 LOADER
// cone retired the former host-resident deploy_tree.go merged-tree read that this replaced. Its
// composition: the PROJECT config via LoadUnifiedViaExecutor + deploykit.ProjectDeployConfig, the
// per-host operator overlay via LoadHostDeployConfigViaExecutor (the cycle-free plugin-side read
// in this package — #55 coneC Unit C2 retired the former deploykit.LoadDeployConfigViaSeam
// host-handler round-trip; a plugin CANNOT call the bare
// deploykit.LoadDeployConfig, which silently no-ops outside charly-core's own init per the
// DeployStateHost placement class),
// merged root-wins via deploykit.MergeDeployConfigs. Returns (nil, nil) on an absent/empty
// project+overlay. This is the shared resolver the #55 Cone A Unit 3a seams (deploy-del-resolve /
// pod-config-project-volume / the check venue+gather host helpers) call so no host handler re-loads
// the tree with a host-resident deploykit projection+merge.
func ResolveMergedTreeViaExecutor(ctx context.Context, ex *sdk.Executor, dir string) (map[string]spec.DeployNode, error) {
	merged, err := ResolveMergedDeployConfigViaExecutor(ctx, ex, dir)
	if err != nil || merged == nil {
		return nil, err
	}
	return merged.Deploy, nil
}

// ResolveMergedDeployConfigViaExecutor is ResolveMergedTreeViaExecutor's whole-document form, for a
// caller that hands a *deploykit.DeployConfig on (the encrypted-volume plan reads a deployment's
// `mount:` map, which the project authors, together with its per-host record). Returns (nil, nil)
// on an absent/empty project+overlay.
func ResolveMergedDeployConfigViaExecutor(ctx context.Context, ex *sdk.Executor, dir string) (*deploykit.DeployConfig, error) {
	if ex == nil {
		return nil, fmt.Errorf("resolve merged tree via executor: no host reverse channel (command not compiled-in?)")
	}
	var projectDC *deploykit.DeployConfig
	if uf, ok, err := LoadUnifiedViaExecutor(ctx, ex, dir); err != nil {
		return nil, err
	} else if ok && uf != nil {
		projectDC = deploykit.ProjectDeployConfig(uf)
	}
	localDC, _ := LoadHostDeployConfigViaExecutor(ctx, ex)
	merged := deploykit.MergeDeployConfigs(projectDC, localDC)
	if merged == nil || merged.Deploy == nil {
		return nil, nil
	}
	return merged, nil
}
