package loaderkit

import (
	"context"
	"fmt"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
)

// resolve_cluster_via_executor.go — the ONE plugin-side resolver for a `cluster: <profile>`.
//
// Two plugins carried their own copy of this mechanism: `hostProjectDir` existed
// byte-identical in candy/plugin-kube's preresolve.go and candy/plugin-kubevirt's cluster.go
// (four call sites), and each then wrapped it in its own five-step `cluster:` resolver
// (`resolveKubeVerbCluster`, `resolveClusterContext`). R3 hoists ONE declaration here and the
// plugins call it, deleting their copies (opencharly/sdk#338). THIS DOCSTRING IS THE SOURCE OF
// TRUTH for the mechanism — a caller's comment should point here, never restate it.

// resolveCluster is ResolveClusterViaExecutor's body, with the kind:kubernetes resolve leg as a
// parameter so every arm is testable without a live host (the seam a plugin's own package-var
// could only reach from its side). Production callers go through the exported wrapper, which
// passes the real helper.
func resolveCluster(
	ctx context.Context,
	ex *sdk.Executor,
	cluster string,
	reference map[string]spec.Resolved,
	resolveKubernetes func(context.Context, *sdk.Executor, string, string, map[string]spec.Resolved) (*spec.ResolvedKubernetes, error),
) (*spec.ResolvedKubernetes, error) {
	if ex == nil {
		return nil, fmt.Errorf("resolving cluster %q: no executor available", cluster)
	}
	view, err := resolveKubernetes(ctx, ex, "", cluster, reference)
	if err != nil {
		return nil, fmt.Errorf("resolving cluster %q: %w", cluster, err)
	}
	// A nil view is the legitimate MISS, handed to the caller as-is.
	return view, nil
}

// resolveClusterContext is the CONTEXT-ONLY view of resolveCluster, kept so every caller written
// against the older contract keeps it exactly: ("", nil) for a miss, a loud error otherwise.
func resolveClusterContext(
	ctx context.Context,
	ex *sdk.Executor,
	cluster string,
	reference map[string]spec.Resolved,
	resolveKubernetes func(context.Context, *sdk.Executor, string, string, map[string]spec.Resolved) (*spec.ResolvedKubernetes, error),
) (string, error) {
	view, err := resolveCluster(ctx, ex, cluster, reference, resolveKubernetes)
	if err != nil || view == nil {
		return "", err
	}
	return view.KubeconfigContext, nil
}

// ResolveClusterViaExecutor resolves a step's `cluster: <profile>` to the resolved
// kind:kubernetes template ITSELF — the kubeconfig FILE (`Kubeconfig`), the CONTEXT inside it
// (`KubeconfigContext`) and the opaque cluster model (`Raw`) — self-loading the project
// plugin-side over the reverse channel (no host round-trip beyond the two seams above).
//
// The FILE is why this view exists: a context NAME alone cannot address an externally-managed
// cluster's per-cluster kubeconfig, so a consumer that only ever sees the context is structurally
// unable to honour the file the template declared.
//
// It returns (nil, nil) for a legitimate MISS — the project declares no such entity — which the
// kube/kubevirt verbs read as "no cluster profile named", leaving the kubeconfig's own
// current-context in force. Every FAILURE is loud and names the cluster: a nil executor, a failing
// project-dir seam, or a failing entity resolve. That asymmetry is deliberate and load-bearing: a
// resolve FAILURE must never be read as "no cluster profile" and silently run against whatever
// current-context the kubeconfig happens to hold (the silent-degradation defect
// opencharly/plugin-kube#15 fixed, and the reason its tests must survive the move here).
func ResolveClusterViaExecutor(ctx context.Context, ex *sdk.Executor, cluster string, reference map[string]spec.Resolved) (*spec.ResolvedKubernetes, error) {
	return resolveCluster(ctx, ex, cluster, reference, ResolveKubernetesEntityViaExecutor)
}

// ResolveClusterContextViaExecutor resolves a step's `cluster: <profile>` to the concrete
// kubeconfig CONTEXT of the named kind:kubernetes entity — the context-only view of
// ResolveClusterViaExecutor, kept for callers that need nothing else.
//
// It returns ("", nil) for a legitimate MISS — the project declares no such entity — which the
// kube/kubevirt verbs read as "no cluster profile named", leaving the kubeconfig's own
// current-context in force. Every FAILURE is loud and names the cluster: a nil executor, a failing
// project-dir seam, or a failing entity resolve. That asymmetry is deliberate and load-bearing: a
// resolve FAILURE must never be read as "no cluster profile" and silently run against whatever
// current-context the kubeconfig happens to hold (the silent-degradation defect
// opencharly/plugin-kube#15 fixed, and the reason its tests must survive the move here).
func ResolveClusterContextViaExecutor(ctx context.Context, ex *sdk.Executor, cluster string, reference map[string]spec.Resolved) (string, error) {
	return resolveClusterContext(ctx, ex, cluster, reference, ResolveKubernetesEntityViaExecutor)
}
