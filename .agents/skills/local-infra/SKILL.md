---
name: local-infra
description: |-
  Go file map for the host side of `local:` + VM deploy execution — deploy_chain.go, sshconfig, hostdistro, install_ledger, builder_run, reverse_ops, deploy_ref. Use before reading/modifying those files or debugging local/VM deploy.
---

# Local Infra — Go files that support target:local deployments

## Overview

The `InstallPlan` IR (see `/charly-internals:install-plan`) is the central data type. The `local:` and `vm:` substrates are BOTH served OUT-OF-PROCESS by external plugins (`deploy:local` via `candy/plugin-deploy-local`, `deploy:vm` via `candy/plugin-deploy-vm`): `pluginDeployTarget` (`charly/unified_targets.go`, S3b) hands each the IR — via `candy/plugin-fleet`'s `Invoke(OpDeployDispatch)` reaching the substrate's own `InvokeProvider` — over the executor reverse channel, and the plugin walks it via the SAME `sdk/kit.WalkPlans` (the vm one over the guest `SSHExecutor`, so the walk runs inside the guest). These HOST-side supporting files back those external walks for each concrete concern: distro detection, ledger I/O, builder-container invocation, ReverseOp execution (teardown), service rendering, ref resolution, the host-executor pick (`rootExecutorForDeployNode`), and the managed ssh-config fragment that VMs publish on create. The host-engine step kinds the plugin cannot render itself (Builder / LocalPkgInstall / SystemPackages / act-verb Op / ExternalPlugin) run on the host via the `RunHostStep` reverse-channel RPC; the plugin renders the remaining shell/file/service steps itself via the kit equivalents (`sdk/kit/profile.go`, `render.go`).

## File map

| File | Purpose | Key exports |
|---|---|---|
| `candy/plugin-fleet/node_resolve.go` | `lookupLocalTemplate` — resolves a `kind: local` template by name PLUGIN-SIDE (the resolved-project envelope + a direct `InvokeProvider(kind,"local",OpResolve)` call, no LoadUnified). The former `charly/local_spec.go` (DELETED, K-wave 2) core-only `findLocalSpec` DIED once this became its last consumer's resolver too (#55 W3 B3) | `lookupLocalTemplate` |
| `sdk/deploykit/deploy_chain.go` | `rootExecutorForDeployNode` — picks the root `DeployExecutor` for a `local:` deploy node (`ShellExecutor` for `host:local`/absent, `SSHExecutor` for `host:<user@machine>`) (moved from `charly/deploy_chain.go`) | `rootExecutorForDeployNode` |
| `charly/unified_targets.go` + `plugin-fleet/candy/plugin-fleet/deploy_target.go` | S3b: `pluginDeployTarget` (thin, data-only core proxy) + the plugin-side `runDeployDispatch` orchestration — Add/Test/Update/Del lifecycle for the externalized `local:` substrate (and kubernetes) over the executor reverse channel; records/replays teardown ops via the ledger (full detail in `/charly-internals:install-plan`). Replaces the DELETED `charly/deploy_target_external.go` (`externalDeployTarget`) | `pluginDeployTarget`, `runDeployDispatch` |
| `sdk/kit/sshconfig.go` | `ssh_config` fragment writer in the configuration root (managed-block protocol) | `kit.WriteVmSshStanza`, `kit.RemoveVmSshStanza`, `kit.ListVmSshAliases`, `kit.EnsureSshConfigInclude`, `kit.RemoveSshConfigInclude`, `kit.VmSshAlias`, `kit.SshFragmentPath`, `kit.SshConfigPath` |
| `spec/exec/deploy_executor_ssh.go` | Credential-free `SSHExecutor` (no `-i`, no host-key overrides) | `SSHExecutor` |
| `spec/exec/deploy_executor.go` | `ShellExecutor` — local shell venue | `ShellExecutor` |
| `sdk/vmshared/hostdistro.go` | Detect host distro from `/etc/os-release`; glibc preflight | `HostDistro`, `DetectHostDistro`, `DetectHostGlibc`, `CompareGlibc`, `distroIDAliases` |
| `sdk/kit/install_ledger.go` | Flock-serialized JSON ledger at `~/.config/charly/installed/` (moved from `charly/install_ledger.go`) | `LedgerPaths`, `LedgerLock`, `DeployRecord`, `CandyRecord`, `StepRecord`, `AcquireLedgerLock`, `AddCandyDeployment`, `RemoveCandyDeployment` |
| `spec/exec/builder_run.go` | `podman run <builder>` wrapper for compile-needing layers (moved from `charly/builder_run.go`) | `BuilderRun`, `BuilderRunOpts`, `UserScopeBindMounts`, `UserScopeEnv` |
| `sdk/kit/profile.go` | bash/zsh/fish detection + managed-block fencing + env.d I/O (the former `charly/shell_profile.go` is DELETED, K-wave 2) | `ShellKind`, `DetectShellFromPath`, `EnvdDir`, `RenderEnvdBody`, `RemoveEnvdFile`, `ManagedBlockBody`, `RemoveManagedBlockAt` (the per-candy `shell_snippet:` teardown strip, called by `reverseRemoveManaged`), `ShellInitFilePath` (the block-SPLICE itself is kit's, `sdk/kit/profile.go`) |
| `sdk/kit/reverse_ops.go` | Execute `ReverseOp` slices in LIFO order via per-kind handlers + render each `ReverseOpPackageRemove`'s host removal command from the format's `uninstall_template` at record time (moved from `charly/reverse_ops.go`) | `runReverseOps`, `ReverseExecutor` interface, 15 reverse handlers, `fillReverseUninstallCmds` (called by `candy/plugin-fleet`'s `recordDeploy`, S3b, before ledger-persist — the aur builder emits an EMPTY `UninstallCmd` and defers to this host render; `reversePackageRemove` errors loudly on an empty command at teardown) |

**Managed block is written by the deploy walk's finalizer.** The env.d-sourcing block is written by `kit.WalkPlans`'s finalizer (`ensureVenueManagedBlock`) over the served executor — `GetFile` the existing rc, merge the fenced block, `PutFile` it back — for BOTH the external `local:` deploy (the host executor) AND the external `vm:` deploy (the guest `SSHExecutor`, so it lands on the guest fs). The shared body/path helpers stay in `shell_profile.go` (`ManagedBlockBody`, `ShellInitFilePath`); the block-splice itself is kit's (`sdk/kit/profile.go`); the plugin renders the equivalent via the kit primitives (`sdk/kit/profile.go`). The env.d-sourcing global block's teardown is the symmetric concern of that same walk; the per-candy `shell_snippet:` block is stripped on teardown by `reverseRemoveManaged` → `RemoveManagedBlockAt` (local) or its rendered in-place strip script (remote). `home` is the DESTINATION user's home — the guest home for a VM deploy (see `/charly-internals:vm-deploy-target`).
| `sdk/deploykit/compile_service_steps.go` | Render `ServiceEntry` → systemd unit / supervisord INI (relocated from the deleted `charly/service_render.go`, #55 W3 B4) | `ServiceEntry`, `ServiceOverrides`, `RenderService`, `RenderedService` |
| `candy/plugin-fleet/deploy_ref.go` | Unified 4-form ref resolver (relocated from the deleted `charly/deploy_ref.go`, K-wave 2) | `DeployRef`, `RefKind`, `RefSource`, `ResolveDeployRef`, `classifyYAMLFile` |

## Credential-free SSHExecutor

`SSHExecutor` carries `User`, `Host`, `Port`, `Args`, `ConnectTimeout` — no `KeyPath`, no `KnownHostsFile`, no host-key overrides. `sshBaseArgs` emits only `-o LogLevel=ERROR` + `-o ConnectTimeout=…` plus optional `-p <port>` plus the deployment's pass-through `Args` plus the destination. `ssh(1)` reads `~/.ssh/config` + `ssh-agent` for everything else.

For VM destinations the Host field is the managed alias `charly-<vmname>`, written into the managed fragment (below) by `charly vm create`. Both `User` and `Port` are left empty — the alias's Host stanza supplies them.

## Managed ssh-config fragment

Pattern mirrors `sdk/kit/profile.go` (the env.d managed block in `~/.profile` / `~/.zshenv` / `~/.config/fish/conf.d/charly.fish` — the former `charly/shell_profile.go` is DELETED, K-wave 2):

- Fence markers: `# opencharly:begin (managed by charly; do not edit inside this block)` … `# opencharly:end`.
- The fragment is `ssh_config` in the configuration root (`SshFragmentPath`, resolved by `spec/storeroot`: `$XDG_CONFIG_HOME/charly`, or `CHARLY_CONFIG_HOME`), so a run with its own configuration root writes its own aliases.
- `WriteVmSshStanza` writes/replaces a Host stanza inside the managed block of that fragment. Multiple stanzas coexist, sorted by alias for deterministic output.
- `EnsureSshConfigInclude` ensures this root's `Include` line is in the managed block of `~/.ssh/config`. The block holds one line per root and is edited under `~/.ssh/config.lock`, so roots used at the same time keep each other's lines.
- `RemoveVmSshStanza` returns the count of remaining stanzas; when zero the fragment file is deleted.
- `RemoveSshConfigInclude` strips this root's `Include` line, and the block with the last one; when `~/.ssh/config` becomes empty, the file is deleted.
- `VmSshAlias("check-arch-vm")` → `"charly-check-arch-vm"`. Unique within the managed fragment.

## Ledger at `~/.config/charly/installed/`

Every target:local deploy writes a `DeployRecord` and per-layer `CandyRecord`s with `deployed_by:` refcount semantics. See the file map above for the JSON shapes.

Each record is **egress-validated** (`ValidateEgressValue` against `#DeployRecord` / `#CandyRecord`) before the JSON is written — on the host (`writeJSONAtomic`) and guest (`*Via` executor heredoc) paths alike — so a record missing its identity/time fields fails the deploy instead of silently corrupting teardown. Owned by `/charly-internals:egress`.

## The local document holds more than deployments

The local `charly.yml` also carries `provides:`, `volume` nodes, `cache:`, `ledger:` and `system:`. A writer changes only the keys it owns, and `deploykit.CleanDeployEntry` removes the file only when the removed entry and `provides:` are all it held. A test of a writer or a cleaner starts from a document that also holds another writer's key and asserts that key survives.

## A volume fill does not wait when it has nothing to write

`deploykit.FillVolume` seeds a volume once (D-VOL-4). A fill holds the volume node lock, `<state>/volume/<name>.lock`, until it ends, and a `background: true` pull holds it for its whole run. The fill therefore tries that lock without waiting first (`lock.AcquireFileLock(..., false)`): when it is busy and the volume already holds content with no `.filling` marker, the seed has nothing to do and returns at once; otherwise it waits for the lock and decides again under it.

A lock that guards work is tried before it is waited on. A waiter that has nothing to write should never block on another holder.

## A merge copy adds one missing entry at a time

A busybox `cp -n` skips an existing directory whole: `cp -n src/. dst/` copies nothing when `dst` exists and still exits 0. `deploykit.mergeCopyScript` is the one merge copy (D-VOL-4): it walks the source with `find`, creates each directory the destination lacks, and copies an entry only when nothing is at its destination. A merge copy runs under the image's own `sh` (`cp -a`) or the busybox scratch-data helper (`cp -dR`); prove a script that relies on `cp` under a real busybox against a temporary tree before trusting it.

## An encrypted mount's host is its cipher store

`deploykit.encVolumes` (`enc_probe.go`) lists a deployment's encrypted volumes for `verb:enc`. An encrypted `mount:` entry is an implicit inner node configured by `type` and `host` (D-VOL-2): with `host` it keeps its cipher at that host (`kit.ExpandHostHome`), or at `$CHARLY_DATA_HOME/volume/<R>` without one, and its plaintext is always at `$CHARLY_RUNTIME_DIR/volume/<R>` (D-VOL-3). The container mounts the plaintext directory, never the cipher store.

## Large staging lives below the cache root, never in `$TMPDIR`

A host-side step that stages something that can be large — a builder's output and its artifact tarball, an extract stage, a flattened VM disk for a box, an image archive — creates its entry with `os.MkdirTemp`/`os.CreateTemp` inside `storekit.StagingRoot()`: the directory `staging` below the cache root, on its disk-backed filesystem. `$TMPDIR` is often a RAM tmpfs with ONE per-user quota shared by every process of the user, so a disk-sized copy there either fails (`Disk quota exceeded`, which fails a VM bed's `vm-build` or `deploy-add`) or holds that much RAM while it exists. A small temp (an OCR png, a grader prompt, unit files) does go in `$TMPDIR`, always through `proc.MkdirTempHeld` / `proc.CreateTempHeld`. The hold marks it live, so charly's stale-temp sweep, which reaps any `charly-*` entry that is neither held nor open, cannot remove it while it is in use, including after it is closed and handed to a subprocess by path. The creator keeps the hold until the last reader is done, and removes and unregisters the temp itself. `storekit`'s `TestNoUnheldTempInTMPDIR` walks the module's code outside of tests and fails on any `os.MkdirTemp("", …)` / `os.CreateTemp("", …)`.

## Cross-References

- `/charly-internals:install-plan` — the IR these files support; full step-kind catalogue.
- `/charly-internals:go` — overall Go code map; Kong framework; mode-purity invariant.
- `/charly-local:local-deploy` — user-facing target:local surface.
- `/charly-core:deploy` — command family overview.
- `/charly-image:layer` — unified `service:` schema authored by layer authors.

## When to Use This Skill

**MUST be invoked** when reading or modifying any of the listed files; when debugging target:local ledger state or ssh-config fragment behavior; when adding a new `ReverseOpKind` handler, a new shell to the detection map, or a new distro ID alias; or when extending the ref resolver to accept a new ref form.
