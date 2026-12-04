package kit

// walk.go — WalkPlans: the OUT-OF-PROCESS deploy-plan walk. An external deploy/step plugin
// receives the host's InstallPlan VIEWS (the serializable per-step IR) and EXECUTES each
// step on the venue over the reverse channel. The split is fixed:
//
//   - PLUGIN-RENDERABLE kinds (Op write/cmd/mkdir/link/setcap/download/copy, File,
//     ShellHook, ShellSnippet, ServicePackaged, ServiceCustom, RepoChange) the plugin
//     renders + executes ITSELF via the F2 legs (RunSystem/RunUser/PutFile/GetFile), using
//     the SHARED pure render helpers (render.go / profile.go).
//   - HOST-ENGINE kinds (Builder, LocalPkgInstall, SystemPackages, Extract, an act-verb Op,
//     ExternalPlugin, and Reboot) the plugin CANNOT execute itself — they need in-core host
//     machinery (podman/makepkg, the project DistroConfig, the provider registry, a nested
//     broker, the deterministic boot_id reboot poll) — so it dials RunHostStep and the host
//     runs them against the same venue executor (Reboot only on a charly-owned VM guest).
//
// Teardown ops: for the plugin-renderable kinds the host pre-computed step.Reverse() into
// view.ReverseOps (Fork A), so the plugin ECHOES them — the Reverse() rule stays ONCE in
// package main (R3). The host-engine kinds return their reverse ops from RunHostStep. The
// caller folds the combined slice into its DeployReply.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/opencharly/spec/spec"
)

// DeployExecutor is the reverse-channel surface WalkPlans drives. charly's plugin SDK
// *Executor satisfies it structurally (identical method set), so a plugin passes its
// sdk.Executor straight through — kit need not import the SDK (no cycle).
type DeployExecutor interface {
	// Venue returns the host executor's stable venue identifier.
	Venue(ctx context.Context) (string, error)
	// RunSystem runs a root (sudo) script on the venue; optsJSON is a marshalled EmitOpts (nil ok).
	RunSystem(ctx context.Context, script string, optsJSON []byte) error
	// RunUser runs an unprivileged script on the venue.
	RunUser(ctx context.Context, script string, optsJSON []byte) error
	// PutFile places content at a path on the venue (ownerRoot → root:root). Binary-safe.
	PutFile(ctx context.Context, remotePath string, content []byte, mode uint32, ownerRoot bool) error
	// GetFile reads a venue file back to the host (asRoot reads via sudo).
	GetFile(ctx context.Context, path string, asRoot bool) ([]byte, error)
	// RunCapture runs a command on the venue, returning stdout/stderr/exit separately.
	RunCapture(ctx context.Context, script string) (stdout, stderr string, exit int, err error)
	// RunHostStep drives a HOST-ENGINE step on the host engine + applies onto the venue,
	// returning the step's recorded reverse ops.
	RunHostStep(ctx context.Context, step spec.InstallStepView, optsJSON []byte) ([]spec.ReverseOp, error)
}

// WalkOpts tunes the walk. All fields optional — WalkPlans probes the venue for the shell +
// home it needs (the env.d managed-block finalizer) when they are not supplied.
type WalkOpts struct {
	// Shell overrides the detected venue login shell for the managed-block finalizer.
	Shell ShellKind
	// Home overrides the detected venue home. When empty WalkPlans probes `$HOME`.
	Home string
	// Emit is the deploy's own emit options (a substrate decodes them from #DeployVenue.opts):
	// every HOST-ENGINE step the walk hands back to the host runs under them, so a host step on
	// the venue honours the flags the deploy was started with — --dev-local-pkg among them.
	// Zero options are what a walk without a deploy behind it passes.
	Emit spec.EmitOpts
}

// scope mirrors spec.ScopeSystem for the system-vs-user privilege decision.
func isSystem(s spec.Scope) bool { return s == spec.ScopeSystem }

// WalkPlans executes every plan's steps on the venue and returns the combined teardown ops
// (plugin-renderable kinds echo the host-computed view.ReverseOps; host-engine kinds return
// theirs from RunHostStep). The caller folds them into its DeployReply.
func WalkPlans(ctx context.Context, exec DeployExecutor, plans []spec.InstallPlanView, opts WalkOpts) ([]spec.ReverseOp, error) {
	var reverse []spec.ReverseOp
	sawShellHook := false
	// The deferred {{.Home}} token is resolved against the VENUE's home before any step
	// runs. The OCI target does this at emit (OCITarget.emitPlan → spec.ResolveHome); the
	// machine-venue walk had no equivalent, so a home-relative `copy:`/`download:` `to:`
	// reached PutFile carrying the literal token and created a directory named
	// "{{.Home}}" in the venue instead of landing in the real home.
	//
	// Probed LAZILY: only a plan that actually carries the token pays the extra
	// RunCapture, so the common case costs nothing.
	home := opts.Home
	homeProbed := home != ""
	for i := range plans {
		for j := range plans[i].Steps {
			if !stepCarriesHomeToken(&plans[i].Steps[j]) {
				continue
			}
			if !homeProbed {
				h, err := probeVenueHome(ctx, exec)
				if err != nil {
					return nil, err
				}
				home, homeProbed = h, true
			}
			resolveStepHome(&plans[i].Steps[j], home)
		}
	}
	// The host steps' options, marshalled once in the reverse channel's EmitOpts form (the
	// optsJSON every DeployExecutor leg takes). The wire-built EmitOpts carries no live field.
	hostOpts, err := json.Marshal(opts.Emit)
	if err != nil {
		return nil, fmt.Errorf("WalkPlans: marshal host-step options: %w", err)
	}
	for _, p := range plans {
		for _, step := range p.Steps {
			ops, err := walkStep(ctx, exec, step, hostOpts)
			if err != nil {
				return nil, fmt.Errorf("walk step %q (candy=%s): %w", step.Kind, step.CandyName, err)
			}
			reverse = append(reverse, ops...)
			if step.Kind == "ShellHook" {
				sawShellHook = true
			}
		}
	}
	// env.d managed-block finalizer: ensure the venue's shell init sources the env.d dir.
	// Only when a ShellHook step actually wrote an env.d file (no env contributions → no
	// managed block, matching the in-proc target's behaviour).
	if sawShellHook {
		if err := ensureVenueManagedBlock(ctx, exec, opts); err != nil {
			return nil, fmt.Errorf("env.d managed block: %w", err)
		}
	}
	return reverse, nil
}

// walkStep executes ONE step view on the venue and returns its teardown ops.
func walkStep(ctx context.Context, exec DeployExecutor, step spec.InstallStepView, hostOpts []byte) ([]spec.ReverseOp, error) {
	switch step.Kind {
	// ---- HOST-ENGINE kinds → RunHostStep (the host runs the in-core machinery). ----
	case "Builder", "LocalPkgInstall", "SystemPackages", "Extract":
		return exec.RunHostStep(ctx, step, hostOpts)
	case "ExternalPlugin":
		return exec.RunHostStep(ctx, step, hostOpts)
	case "Reboot":
		// A `reboot: true` layer. The host owns the reboot engine (record the guest boot_id,
		// fire the reboot, poll until the boot_id changes + the executor reconnects — a
		// deterministic primitive the leaf plugin cannot replicate). The host is VENUE-AWARE:
		// it reboots a charly-owned VM guest but skip-and-notes a host venue (target:local),
		// so this routing is uniform while the reboot policy stays host-side. No teardown op.
		return exec.RunHostStep(ctx, step, hostOpts)
	case "Op":
		// An act-verb Op (a builtin ProvisionActor: Plugin set and not the `command` verb)
		// needs the in-proc registry — route to RunHostStep. Every other Op variant is
		// plugin-renderable below.
		if step.Op != nil && step.Op.Plugin != "" && step.Op.Plugin != "command" {
			return exec.RunHostStep(ctx, step, hostOpts)
		}
		return walkOp(ctx, exec, step)

	// ---- PLUGIN-RENDERABLE kinds → executed here via the F2 legs; echo view.ReverseOps. ----
	case "File":
		return walkFile(ctx, exec, step)
	case "ShellHook":
		return walkShellHook(ctx, exec, step)
	case "ShellSnippet":
		return walkShellSnippet(ctx, exec, step)
	case "ServicePackaged":
		return walkServicePackaged(ctx, exec, step)
	case "ServiceCustom":
		return walkServiceCustom(ctx, exec, step)
	case "RepoChange":
		return walkRepoChange(ctx, exec, step)
	default:
		// An EXTERNAL (plugin-contributed) step kind (F3): "external:<word>". Like every other
		// host-engine kind it routes to RunHostStep — the host reconstructs the opaque step from
		// the view (its declared Scope/Venue/Gate + Payload) and dispatches it to the serving
		// class:step plugin over the reverse channel (the leaf plugin cannot run another plugin).
		// ONE open arm for EVERY external word — no per-kind case (the open default arm).
		if strings.HasPrefix(step.Kind, "external:") {
			return exec.RunHostStep(ctx, step, hostOpts)
		}
		return nil, fmt.Errorf("WalkPlans: unsupported step kind %q", step.Kind)
	}
}

// walkOp renders + runs a plugin-renderable Op. copy stages a candy file via PutFile;
// every other structured verb renders to a shell command run by scope. Echoes the
// host-computed reverse ops.
func walkOp(ctx context.Context, exec DeployExecutor, step spec.InstallStepView) ([]spec.ReverseOp, error) {
	op := step.Op
	if op == nil {
		return nil, nil
	}
	if op.Copy != "" {
		src := filepath.Join(step.CandyDir, op.Copy)
		dst := step.To
		if dst == "" {
			dst = op.To
		}
		if dst == "" {
			dst = op.Copy
		}
		content, err := os.ReadFile(src)
		if err != nil {
			return nil, fmt.Errorf("read copy source %s: %w", src, err)
		}
		if err := exec.PutFile(ctx, dst, content, ParseTaskMode(op.Mode, 0o644), isSystem(step.Scope)); err != nil {
			return nil, err
		}
		return step.ReverseOps, nil
	}
	cmd, handled := RenderOpCommand(op, step.CtxPath, step.CandyVars)
	if !handled {
		return nil, fmt.Errorf("op has no plugin-renderable verb (an act-`plugin:` verb must route to RunHostStep): %+v", op)
	}
	if cmd == "" {
		return step.ReverseOps, nil
	}
	// `unless_exists` is a capability GATE: when the named path already exists, skip the
	// step. The container build emitter honours it (deploykit.EmitDownload/EmitCmd via
	// kit.WrapUnlessExists*), but the host/machine-venue renderer did NOT — so a
	// `download:` step guarded by `unless_exists:` ran unconditionally on a host where
	// the tool was already installed (RCA 2026-09-26: layer-kubernetes' helm step, guarded
	// on /usr/bin/helm, re-ran and failed on Arch where the package already provides it).
	//
	// The host venue runs the rendered command as a SCRIPT (RunSystem/RunUser), not a
	// Containerfile RUN line, so the Block form (newline-terminated `{ list; }`) is always
	// correct here — and is REQUIRED for the multi-line payloads (a `download:` script, a
	// `write:` heredoc, a multi-line `run:` command). The inline `;` form is only safe for a
	// complete single simple command and would corrupt a payload with a trailing newline
	// (`…{ : ; <script>\n; }; fi` → `syntax error near unexpected token ';'`).
	if guard := strings.TrimSpace(op.UnlessExists); guard != "" {
		cmd = WrapUnlessExistsBlock(cmd, guard, "step")
	}
	if err := runByScope(ctx, exec, step.Scope, cmd); err != nil {
		return nil, err
	}
	return step.ReverseOps, nil
}

// walkFile reads the source file on the host and places it on the venue.
func walkFile(ctx context.Context, exec DeployExecutor, step spec.InstallStepView) ([]spec.ReverseOp, error) {
	content, err := os.ReadFile(step.Source)
	if err != nil {
		return nil, fmt.Errorf("read file source %s: %w", step.Source, err)
	}
	mode := step.Mode
	if mode == 0 {
		mode = 0o644
	}
	if err := exec.PutFile(ctx, step.Dest, content, mode, isSystem(step.Scope)); err != nil {
		return nil, err
	}
	return step.ReverseOps, nil
}

// walkShellHook renders the env.d body and places it at the host-resolved EnvFile.
func walkShellHook(ctx context.Context, exec DeployExecutor, step spec.InstallStepView) ([]spec.ReverseOp, error) {
	dest := step.EnvFile
	if dest == "" {
		// The host populates EnvFile in prepareReverseState; an empty value means no venue
		// home was resolved — nothing to write.
		return step.ReverseOps, nil
	}
	body := RenderEnvdBody(step.CandyName, step.EnvVars, step.PathAdd)
	if err := exec.PutFile(ctx, dest, []byte(body), 0o644, false); err != nil {
		return nil, err
	}
	return step.ReverseOps, nil
}

// walkShellSnippet writes a per-(candy,shell) init snippet: a whole-file drop-in
// (UseDropin) or a managed-block append into the existing rc file.
func walkShellSnippet(ctx context.Context, exec DeployExecutor, step spec.InstallStepView) ([]spec.ReverseOp, error) {
	ownerRoot := isSystem(step.Scope)
	if step.UseDropin {
		body := step.Snippet
		if !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		if err := exec.PutFile(ctx, step.Destination, []byte(body), 0o644, ownerRoot); err != nil {
			return nil, err
		}
		return step.ReverseOps, nil
	}
	existing, err := exec.GetFile(ctx, step.Destination, ownerRoot)
	if err != nil && !IsNotFound(err) {
		return nil, fmt.Errorf("read %s: %w", step.Destination, err)
	}
	updated := ReplaceOrAppendManagedBlock(string(existing), strings.TrimRight(step.Snippet, "\n"), step.Marker)
	if err := exec.PutFile(ctx, step.Destination, []byte(updated), 0o644, ownerRoot); err != nil {
		return nil, err
	}
	return step.ReverseOps, nil
}

// walkServicePackaged writes the optional drop-in and enables the packaged unit.
func walkServicePackaged(ctx context.Context, exec DeployExecutor, step spec.InstallStepView) ([]spec.ReverseOp, error) {
	if step.OverridesText != "" && step.OverridesPath != "" {
		if err := exec.PutFile(ctx, step.OverridesPath, []byte(step.OverridesText), 0o644, isSystem(step.TargetScope)); err != nil {
			return nil, err
		}
		if err := ReloadDaemon(ctx, exec, step.TargetScope); err != nil {
			return nil, err
		}
	}
	if step.Enable {
		if err := EnableUnit(ctx, exec, step.Unit, step.TargetScope); err != nil {
			return nil, err
		}
	}
	return step.ReverseOps, nil
}

// walkServiceCustom writes the rendered unit file and enables it.
func walkServiceCustom(ctx context.Context, exec DeployExecutor, step spec.InstallStepView) ([]spec.ReverseOp, error) {
	if step.UnitPath == "" || step.UnitText == "" {
		return nil, fmt.Errorf("service %s: no unit text rendered", step.Name)
	}
	if err := exec.PutFile(ctx, step.UnitPath, []byte(step.UnitText), 0o644, isSystem(step.TargetScope)); err != nil {
		return nil, err
	}
	if err := ReloadDaemon(ctx, exec, step.TargetScope); err != nil {
		return nil, err
	}
	if step.Enable {
		if err := EnableUnit(ctx, exec, step.Name, step.TargetScope); err != nil {
			return nil, err
		}
	}
	return step.ReverseOps, nil
}

// walkRepoChange writes a repo config file (root-owned, system scope).
func walkRepoChange(ctx context.Context, exec DeployExecutor, step spec.InstallStepView) ([]spec.ReverseOp, error) {
	if err := exec.PutFile(ctx, step.File, []byte(step.Content), 0o644, true); err != nil {
		return nil, err
	}
	return step.ReverseOps, nil
}

// ---- helpers ----

// runByScope runs a rendered command on the venue as root (system) or user.
func runByScope(ctx context.Context, exec DeployExecutor, scope spec.Scope, script string) error {
	if isSystem(scope) {
		return exec.RunSystem(ctx, script, nil)
	}
	return exec.RunUser(ctx, script, nil)
}

// EnableUnit runs `systemctl [--user] enable --now <unit>` on the venue. Exported for the
// workflow/lowering path, which enables a generated TIMER unit beside the engine's own
// deploy steps — the deployment walk and the workflow lowering must drive systemd through
// ONE call site (R3).
func EnableUnit(ctx context.Context, exec DeployExecutor, unit string, scope spec.Scope) error {
	if scope == spec.ScopeUser {
		return exec.RunUser(ctx, "systemctl --user enable --now "+ShQuoteArg(unit), nil)
	}
	return exec.RunSystem(ctx, "systemctl enable --now "+ShQuoteArg(unit), nil)
}

// ReloadDaemon runs `systemctl [--user] daemon-reload` so a freshly-written unit/drop-in is
// picked up before enable. Exported alongside EnableUnit (R3): one daemon-reload call site.
func ReloadDaemon(ctx context.Context, exec DeployExecutor, scope spec.Scope) error {
	if scope == spec.ScopeUser {
		return exec.RunUser(ctx, "systemctl --user daemon-reload", nil)
	}
	return exec.RunSystem(ctx, "systemctl daemon-reload", nil)
}

// ensureVenueManagedBlock inserts/updates the env.d-sourcing managed block in the venue's
// shell init file (the finalizer the in-proc target runs after every deploy). Probes the
// venue's $HOME + $SHELL when not supplied in opts.
func ensureVenueManagedBlock(ctx context.Context, exec DeployExecutor, opts WalkOpts) error {
	home := opts.Home
	if home == "" {
		// ONE probe implementation, shared with the {{.Home}} token resolution in
		// WalkPlans (R3) — the two used to carry the same inline RunCapture.
		h, err := probeVenueHome(ctx, exec)
		if err != nil {
			return err
		}
		home = h
	}
	shell := opts.Shell
	if shell == "" {
		out, _, _, err := exec.RunCapture(ctx, `printf %s "${SHELL:-/bin/bash}"`)
		if err != nil {
			return fmt.Errorf("probe venue shell: %w", err)
		}
		shell = DetectShellFromPath(strings.TrimSpace(out))
	}
	path := ShellInitFilePath(shell, home)
	body := ManagedBlockBody(shell, home)
	existing, err := exec.GetFile(ctx, path, false)
	if err != nil && !IsNotFound(err) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	updated := ReplaceOrAppendManagedBlock(string(existing), body, "")
	return exec.PutFile(ctx, path, []byte(updated), 0o644, false)
}

// IsNotFound reports whether err means "the path does not exist". It is the ONE classifier for
// a missing file read back over the DeployExecutor reverse channel, shared by every GetFile
// caller that must tolerate absence: the env.d managed-block read above, the substrate deploy
// ledger (install_ledger.go, where a fresh guest legitimately has no charly.yml yet), and
// deploykit's `optional:` artifact retrieval. It recognizes a local not-found sentinel
// (`errors.Is(err, fs.ErrNotExist)`, so a wrapped one counts too) as well as
// the text a remote read produces — `ssh cat` reports "No such file or directory", `ls`
// reports "cannot access", and a tool that names the path without the errno wording reports a
// bare "not found".
//
// Anything else is NOT tolerated: a permission denial, a broken channel, or a syntax error in
// the substrate's charly.yml stays a loud failure, because treating it as "absent" would let
// the caller silently overwrite a file it could not read.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "No such file or directory") ||
		strings.Contains(msg, "no such file") ||
		strings.Contains(msg, "cannot access") ||
		strings.Contains(msg, "not found")
}

// stepCarriesHomeToken reports whether any home-bearing field of the view still holds the
// deferred token, so the venue home is probed only when it is actually needed.
func stepCarriesHomeToken(step *spec.InstallStepView) bool {
	for _, f := range homeBearingFields(step) {
		if strings.Contains(*f, spec.HomeToken) {
			return true
		}
	}
	for _, m := range []map[string]string{step.EnvVars} {
		for _, v := range m {
			if strings.Contains(v, spec.HomeToken) {
				return true
			}
		}
	}
	for _, l := range [][]string{step.PathAdd, step.PathAppend} {
		for _, v := range l {
			if strings.Contains(v, spec.HomeToken) {
				return true
			}
		}
	}
	return false
}

// resolveStepHome substitutes the deferred token in every home-bearing field of a step
// view. Mirrors the field set spec.ResolveHome covers for the concrete steps, so the
// machine venue and the OCI target resolve the SAME places (R3) — a field resolved by
// some other path simply no longer contains the token and is left unchanged.
func resolveStepHome(step *spec.InstallStepView, home string) {
	if home == "" {
		return
	}
	sub := func(s string) string { return strings.ReplaceAll(s, spec.HomeToken, home) }
	for _, f := range homeBearingFields(step) {
		*f = sub(*f)
	}
	for k, v := range step.EnvVars {
		step.EnvVars[k] = sub(v)
	}
	for i, v := range step.PathAdd {
		step.PathAdd[i] = sub(v)
	}
	for i, v := range step.PathAppend {
		step.PathAppend[i] = sub(v)
	}
}

// homeBearingFields is the ONE list of scalar view fields that may carry the token —
// kept in one place so stepCarriesHomeToken and resolveStepHome cannot drift apart.
func homeBearingFields(step *spec.InstallStepView) []*string {
	return []*string{
		&step.To,          // OpStep copy/download destination — the charly#460 defect
		&step.Dest,        // FileStep destination
		&step.ExtractDest, // Extract destination
		&step.UnitPath,    // ServiceCustom unit install path (user scope lives under HOME)
		&step.UnitText,    // ServiceCustom unit body (ExecStart/WorkingDirectory)
		&step.Snippet,     // ShellSnippet body
		&step.Destination, // ShellSnippet destination
	}
}

// probeVenueHome asks the venue for $HOME. Shared by the token resolution above and the
// env.d managed-block finalizer.
func probeVenueHome(ctx context.Context, exec DeployExecutor) (string, error) {
	out, _, _, err := exec.RunCapture(ctx, `printf %s "$HOME"`)
	if err != nil {
		return "", fmt.Errorf("probe venue home: %w", err)
	}
	home := strings.TrimSpace(out)
	if home == "" {
		return "", fmt.Errorf("venue home unresolved")
	}
	return home, nil
}
