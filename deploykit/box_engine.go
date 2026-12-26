package deploykit

import (
	"context"

	"github.com/opencharly/spec/spec"
)

// box_engine.go — the engine a deployment runs on. It is here and not in kit because
// ResolveBoxEngineForDeploy needs LoadDeployConfigForRead, a deploykit-only mechanism (kit cannot
// import deploykit — that would cycle).

// ResolveBoxEngineForDeploy resolves the run engine from the per-host deploy config,
// falling back to globalEngine. No charly.yml (project) dependency.
func ResolveBoxEngineForDeploy(ctx context.Context, boxName, instance, globalEngine string) string {
	if entry, ok := LoadDeployConfigForRead("ResolveBoxEngineForDeploy", ctx).Lookup(boxName, instance); ok && entry.Engine != "" {
		return string(entry.Engine)
	}
	return globalEngine
}

// ResolveBoxEngineFromMeta returns the engine from image metadata labels,
// falling back to globalEngine if not set.
func ResolveBoxEngineFromMeta(meta *spec.BoxMetadata, globalEngine string) string {
	if meta != nil && meta.Engine != "" {
		return meta.Engine
	}
	return globalEngine
}
