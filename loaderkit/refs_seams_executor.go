package loaderkit

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/refs"
	"github.com/opencharly/spec/spec"
)

// refs_seams_executor.go — the ONE executor-backed spec.RefsCollectSeams builder (K-wave 2 cone R1,
// A2). It is the sibling of load_via_executor.go / resolve_via_executor.go in this package: the
// placement-invariant "build the registry-coupled legs from the reverse channel the host threads on
// ctx" helper every plugin that drives a FETCH shares.
//
// It lived as a private `refsSeams` in candy/plugin-loader until A2. candy/plugin-build then needed
// the identical value to call EnsureRepoDownloaded / CollectRemoteRefsOpts itself instead of
// round-tripping through charly's `buildengine-ensure-repo` / `buildengine-collect-remote-refs` host
// legs — and a second private copy there is exactly the R3 duplicate this program removes, so the
// builder is hoisted here and candy/plugin-loader now calls it. Same consolidation the sdk kit
// already applies to LoaderExecutor (load_via_executor.go's doc comment records the precedent).
//
// Every leg goes through the ONE dispatch any plugin uses to reach a peer — the host's
// InvokeProvider, retrieved from the in-proc executor the host threads onto ctx
// (sdk.ExecutorFromContext). The host's own InvokeProvider lazily connects an unregistered target,
// so a peer not yet reached in this process still resolves.

// RefsSeamsFromContext builds the remote-repo fetch legs for one call. ctx MUST carry the host
// reverse channel; a caller without one is a contract bug, not a degraded mode, so it fails loudly
// rather than silently fetching nothing.
func RefsSeamsFromContext(ctx context.Context, identity spec.Ref, reference map[string]spec.Resolved) (spec.RefsCollectSeams, error) {
	ex, ok := sdk.ExecutorFromContext(ctx)
	if !ok {
		return spec.RefsCollectSeams{}, fmt.Errorf("refs: no host reverse channel on context (loader not compiled-in?)")
	}
	return RefsSeamsFromExecutor(ctx, ex, identity, reference), nil
}

// RefsSeamsFromExecutor is the explicit-executor form, for a caller that already holds the
// *sdk.Executor its Invoke was handed (candy/plugin-build's resolve legs) rather than fishing it
// back off ctx.
func RefsSeamsFromExecutor(ctx context.Context, ex *sdk.Executor, identity spec.Ref, reference map[string]spec.Resolved) spec.RefsCollectSeams {
	return spec.RefsCollectSeams{
		Downloader:   peerDownloader{ctx: ctx, ex: ex, identity: identity, reference: reference},
		MigrateCache: func(path string) error { return migrateCacheViaPeer(ctx, ex, identity, path) },
		ResolveLocal: func(body json.RawMessage) (*spec.ResolvedLocal, error) {
			return resolveLocalViaPeer(ctx, ex, identity, reference, body)
		},
		// The env var NAME lives in spec/proc (shared with candy/plugin-check's bed session, which
		// computes its own override independently). spec.RunEnvGet reads a per-invocation RunEnv
		// value from ctx FIRST (a concurrent in-process bed roster) and falls back to os.Getenv
		// (the legacy single-invocation host CLI, which has no RunEnv) — byte-identical to the
		// former plain os.Getenv for the operator path.
		OverrideEnvValue: runEnvValue(ctx, proc.RepoOverrideEnv),
		// The centralized git layer: a process-wide GitClient whose cache lives in
		// the `cache:` section of the PER-HOST charly.yml (~/.config/charly/charly.yml)
		// — the single home for local system state (deployments, ledger, system,
		// cache). Every git operation in the loader goes through it, so a git command
		// runs only when the answer is not already cached (issue #423, #208).
		//
		// It is deliberately NOT keyed by a bed's per-invocation RunEnv (the ctx
		// CHARLY_DEPLOY_CONFIG override): a bed's overlay is an ephemeral temp dir that
		// teardown REMOVES, so a client bound to it would go stale mid-roster. The
		// `cache:` section is a batch-dedupe cache (tags/branches/refs), not deploy
		// STATE — sharing it across a concurrent roster is correct AND faster, and it
		// never touches the operator's `deploy:` entries (the thing bed isolation
		// protects). Beds no longer os.Setenv, so this resolves the real per-host path.
	}
}

// gitClient is the process-wide centralized git layer (spec/refs.GitClient). Its
// cache lives in the `cache:` section of the per-host charly.yml
// (~/.config/charly/charly.yml, honoring the CHARLY_DEPLOY_CONFIG override).
// Constructed once and shared by every loader consumer.
var gitClientOnce sync.Once
var gitClientInstance *refs.GitClient

func gitClient() *refs.GitClient {
	gitClientOnce.Do(func() {
		// NewGitClient("") resolves the default deploy config path — the per-host
		// charly.yml — and reads/writes the `cache:` section there.
		gitClientInstance = refs.NewGitClient("")
	})
	return gitClientInstance
}

// peerDownloader is the spec.RefsDownloader face of the registered refs BACKEND, reached over
// a relayed resolve instead of a typed in-proc handle. The backend itself is unchanged and unaware:
// candy/plugin-refs serves the same Download behind both its typed method and its OpResolve leg.
// Swapping the refs plugin still swaps the backend — that is the whole point of the seam, and it
// survives this move intact.
type peerDownloader struct {
	ctx       context.Context
	ex        *sdk.Executor
	identity  spec.Ref
	reference map[string]spec.Resolved
}

func (d peerDownloader) Download(repoPath, version string) (string, error) {
	nodeIn, err := sdk.NewNodeInput(d.identity, d.reference, spec.RefsDownloadInput{RepoPath: repoPath, Version: version})
	if err != nil {
		return "", fmt.Errorf("refs download: %w", err)
	}
	resJSON, err := d.ex.Resolve(d.ctx, "kind:refs", nodeIn)
	if err != nil {
		return "", err
	}
	var reply spec.RefsDownloadReply
	if len(resJSON) > 0 {
		if uerr := json.Unmarshal(resJSON, &reply); uerr != nil {
			return "", fmt.Errorf("refs download: decode reply: %w", uerr)
		}
	}
	if reply.Dir == "" {
		return "", fmt.Errorf("refs download: backend returned no cache dir for %s@%s", repoPath, version)
	}
	return reply.Dir, nil
}

// migrateCacheViaPeer brings a freshly-fetched remote-repo cache's PROJECT files up to the head
// schema, via the compiled-in command:migrate plugin. `--project-only` never touches the per-host
// overlay (a remote fetch must not mutate the user's deploy state); `--quiet` discards progress
// output; `--dir` targets the cache tree. Byte-identical argv to the deleted core
// autoMigrateCacheProjectOnly.
func migrateCacheViaPeer(ctx context.Context, ex *sdk.Executor, identity spec.Ref, path string) error {
	in, err := sdk.NewMigrateInput(identity, map[string]any{"args": []string{"--project-only", "--quiet", "--dir", path}})
	if err != nil {
		return err
	}
	_, err = ex.Migrate(ctx, "kind:migrate", in)
	return err
}

// resolveLocalViaPeer projects one opaque `kind:local` template body into a *spec.ResolvedLocal via
// candy/plugin-substrate's OpResolve leg — the same request envelope charly's own
// substrate_template_resolve.go builds. One-liner over the shared
// resolveSubstrateViaExecutor/decodeResolveReply envelope (parser consolidation F1.1).
func resolveLocalViaPeer(ctx context.Context, ex *sdk.Executor, identity spec.Ref, reference map[string]spec.Resolved, body json.RawMessage) (*spec.ResolvedLocal, error) {
	res, err := resolveSubstrateViaExecutor(ctx, ex, "local", identity, reference, spec.SubstrateTemplateResolveRequest{Local: &spec.LocalResolveInput{Local: body}})
	if err != nil {
		return nil, err
	}
	var reply spec.LocalResolveReply
	if err := decodeResolveReply(res, &reply, "local resolve"); err != nil {
		return nil, err
	}
	return reply.Resolved, nil
}

// runEnvValue resolves a per-invocation env key via spec.RunEnvGet: a ctx RunEnv value wins (a
// concurrent in-process bed roster threads its own per-bed values), and an absent RunEnv falls
// back to os.Getenv inside spec.RunEnvGet itself (the legacy single-invocation host CLI) — so a
// no-RunEnv host call is byte-identical to the former plain os.Getenv.
func runEnvValue(ctx context.Context, key string) string {
	v, _ := spec.RunEnvGet(ctx, key)
	return v
}
