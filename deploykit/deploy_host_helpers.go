package deploykit

// deploy_host_helpers.go — package-level deploy helpers shared by the SURVIVING deploy
// paths (the external local/vm/pod substrates, all routed through externalDeployTarget)
// after the in-proc local deploy target externalized into candy/plugin-deploy-local.
// Relocated from charly/deploy_host_helpers.go + charly/deploy_add_shared.go (P13-KERNEL,
// the 4/5 sdk lift): these bodies have no charly-core (registry/loader) dependency once
// RemoveEnvdFile is threaded as an injected seam (below) — everything else is kit/spec/
// buildkit types and pure logic.

import (
	"fmt"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// RenderHostPackageCommand renders the host-venue package-install command for a
// SystemPackagesStep from the format's phase.install.host cell in the embedded vocabulary —
// the SAME PhaseTemplate + NewInstallContext + RenderTemplate path deploykit.OCITarget uses for the
// container venue (R3). No hardcoded dnf/apt/pacman dispatch: the format selects the
// template; the command is config-driven.
//
// Returns ("", nil) when the step is not an install-phase step, installs no package and is not a
// check instance's build-under-test section, or the format declares no host cell — all
// "nothing to run", not errors. A check instance's section whose only package is the build under
// test has repos and no package; it renders the format's repo setup without an install, so its
// repositories stay configured (D-CHK-4). Only that section does: a production section with
// repos and no package renders nothing, whatever the vocabulary. A missing DistroConfig /
// format definition IS an error (the deploy can't honor a package step it can't render).
func RenderHostPackageCommand(distroCfg *buildkit.DistroConfig, s *SystemPackagesStep) (string, error) {
	if s.Phase != spec.PhaseInstall || (len(s.Packages) == 0 && !buildUnderTestRepos(toMapSlice(s.RawInstallContext["repo"]))) {
		return "", nil
	}
	return renderHostInstallCell(distroCfg, s.Format, s.RawInstallContext, false)
}

// RenderHostPackageRepoCommand renders one signed package_repo action with the
// existing native host install cell. Use it with format DATA that supports the
// typed repository action; legacy SystemPackagesStep rendering is unchanged.
func RenderHostPackageRepoCommand(distroCfg *buildkit.DistroConfig, format string, repo spec.ActionPackageRepo) (string, error) {
	if repo.Name == "" || repo.Url == "" {
		return "", fmt.Errorf("package_repo requires a name and URL")
	}
	entry := map[string]any{
		"name": string(repo.Name), "url": string(repo.Url),
		// Internal template input, not a field of an authored repository.
		"enable_for_native_repo": true,
	}
	if repo.Gpgkey != "" {
		entry["gpgkey"] = string(repo.Gpgkey)
	}
	return renderHostInstallCell(distroCfg, format, map[string]any{"repo": []map[string]any{entry}}, true)
}

func renderHostInstallCell(distroCfg *buildkit.DistroConfig, format string, context map[string]any, required bool) (string, error) {
	if distroCfg == nil {
		return "", fmt.Errorf("no distro config for format %q host install", format)
	}
	formatDef := distroCfg.FindFormat(format)
	if formatDef == nil {
		return "", fmt.Errorf("no format %q in distro config", format)
	}
	tmpl := buildkit.FormatPhaseTemplate(formatDef, spec.PhaseInstall, spec.VenueHostNative)
	if tmpl == "" {
		if required {
			return "", fmt.Errorf("format %q has no host install cell for package_repo", format)
		}
		return "", nil
	}
	ctx := buildkit.NewInstallContext(context, formatDef.CacheMount)
	cmd, err := buildkit.RenderTemplate(format+"-host-install", tmpl, ctx)
	if err != nil {
		return "", fmt.Errorf("rendering %s host install template: %w", format, err)
	}
	cmd = strings.TrimSpace(cmd)
	if cmd == "" && required {
		return "", fmt.Errorf("format %q rendered no host command for package_repo", format)
	}
	return cmd, nil
}

// HostReverseExec is the ReverseExecutor adapter combining a teardown's gate flags with a
// per-call DryRun + ReverseRunner. Used by the host-teardown path (externalDeployTarget.Del
// for the local/external substrate).
type HostReverseExec struct {
	DryRun          bool
	KeepRepoChanges bool
	KeepServices    bool
	Runner          kit.ReverseRunner
}

func (e *HostReverseExec) ReverseDryRun() bool              { return e.DryRun }
func (e *HostReverseExec) ReverseKeepRepoChanges() bool     { return e.KeepRepoChanges }
func (e *HostReverseExec) ReverseKeepServices() bool        { return e.KeepServices }
func (e *HostReverseExec) ReverseRunner() kit.ReverseRunner { return e.Runner }

// RemoveEnvdFile removes a candy's env.d entry. It is a plain forward to
// kit.RemoveEnvdFile (a pure filesystem helper with zero charly-core
// dependency — the earlier "injected seam, charly-core sets it via init()"
// pattern was residue from before the helper was proven portable; TeardownHostDeploy's
// best-effort call site discards the error either way).
var RemoveEnvdFile = kit.RemoveEnvdFile

// TeardownHostDeploy reverses a single host/external deploy record: for each candy whose
// refcount drops to zero it replays the recorded ReverseOps, removes the env.d file, and
// deletes the candy record; then deletes the deploy record. Only RECORDED ops are
// replayed (record-and-replay). Shared by externalDeployTarget.Del (the local/external
// host-venue teardown).
func TeardownHostDeploy(paths *kit.LedgerPaths, rec *kit.DeployRecord, hostHome string, re kit.ReverseExecutor) error {
	for _, layer := range rec.Candy {
		candyRec, shouldRemove, err := kit.RemoveCandyDeployment(paths, layer, rec.DeployID)
		if err != nil {
			return err
		}
		if !shouldRemove {
			continue
		}
		kit.RunReverseOps(candyRec.ReverseOps, re)
		_ = RemoveEnvdFile(hostHome, layer)
		if err := kit.DeleteCandyRecord(paths, layer); err != nil {
			return err
		}
	}
	return kit.DeleteDeployRecord(paths, rec.DeployID)
}

// BuildArtifactEnv composes the env used for candy-artifact path
// substitution: the resolved secret env first, then the deploy node's
// own env: lines overlaid (last-wins). nil node contributes nothing.
//
// Shared by the local deploy target.Add / the vm deploy's Add path — both feed it
// to RetrieveCandyArtifacts so rewrite rules like ${K3S_KUBECONFIG_SERVER}
// resolve to the declared value rather than a literal placeholder. The
// node is the dispatch-merged DeployNode (never re-read from disk).
func BuildArtifactEnv(secretEnv map[string]string, node *spec.DeployNode) map[string]string {
	env := make(map[string]string, len(secretEnv))
	for k, v := range secretEnv {
		env[k] = v
	}
	if node != nil {
		for _, line := range node.Env {
			if idx := strings.Index(line, "="); idx > 0 {
				env[line[:idx]] = line[idx+1:]
			}
		}
	}
	return env
}
