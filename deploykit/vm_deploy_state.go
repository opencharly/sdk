package deploykit

import (
	"context"

	"github.com/opencharly/spec/spec"
)

// vm_deploy_state.go -- the charly.yml persistence half of the vm deploy path. It is SHARED
// deploy-state logic every deploy plugin (compiled-in or out-of-process) reaches, the same class
// as VmDeployEntryKeys/IsAutoVmDeployEntry, which
// already live here operating on deploykit's own *DeployConfig.
//
// The plugin-primaries-coupled marshal callback (saveDeployConfigNodeForm) is NOT hoistable — the
// marshal needs a charly-package-private registry-derived lookup, pluginPrimaryFor, with no sdk
// exposure today (see charly/deploy_nodeform.go's own header for the proven-but-undeferred HOW) —
// so it stays an INJECTED save callback, mirroring SaveDeployConfig's own marshalNode-callback
// shape. The process-shared deploy-config FLOCK is NO LONGER injected: both bodies below run inside
// MutateDeployConfig (deploy_config_cycle.go), THE one locked read-modify-write cycle every overlay
// writer now shares, so the WHOLE read→decide→write critical section still runs under ONE lock hold
// while the two per-candy lock copies are gone (R3). Splitting the decision logic into a
// separate plugin-side call fed by a stale prior read would reintroduce the lost-update race
// RCA #6/#7 (referenced below) already fixed -- that design was considered and rejected.

// SaveVmDeployState writes the updated VmDeployState into ~/.config/charly/charly.yml for the given
// deploy name. Idempotent — overwrites the deploy.<name>.vm_state block. vmEntity is the kind:vm
// entity the deploy targets ("" → derive from a legacy "vm:<name>" deployName prefix); it is
// persisted as the entry's `vm:` cross-ref so a deploy-keyed entry (a kind:check VM bed, whose
// deploy key e.g. `check-k3s-vm` differs from `vm:<entity>`) carries the linkage teardown needs to
// find + remove it.
//
// The load→modify→save runs inside MutateDeployConfig, so it holds the process-shared blocking
// deploy-config lock across the whole cycle and re-reads the overlay INSIDE that lock. Without
// that, two parallel `charly vm create` persist-auto-port writers (or a vm-create racing a `charly
// deploy add vm:<name>`) load → modify → save the shared ~/.config/charly/charly.yml and silently
// drop each other's entry.
//
// read is the current-state re-read that cycle performs. A nil read falls back to
// LoadDeployConfig — the DeployStateHost-backed host read — so an IN-PROCESS host caller passes nil
// and behaves exactly as before. A plugin caller (out-of-process command:vm) injects its OWN
// loader-backed reader (loaderkit.LoadHostDeployConfigViaExecutor), so SaveVmDeployState does not
// require the DeployStateHost package var -- the same reader-callback shape SaveDeployConfig and
// SaveDeployState use.
func SaveVmDeployState(deployName, vmEntity string, state *spec.VmDeployState, save func(*DeployConfig) error, read func() (*DeployConfig, error), ctx context.Context) error {
	loadBase := read
	if loadBase == nil {
		loadBase = func() (*DeployConfig, error) { return LoadDeployConfig(ctx) }
	}
	_, err := MutateDeployConfig(loadBase, save, func(dc *DeployConfig) (bool, error) {
		saveVmStateInto(dc, deployName, vmEntity, state)
		return true, nil
	}, ctx)
	return err
}

// saveVmStateInto applies the vm-state write to a FRESH overlay read under the deploy-config lock.
// Split out of SaveVmDeployState only so the mutation is a plain function over fresh state — the
// shape MutateDeployConfig requires and the reason the lock never has to span a caller's
// orchestration.
// VmDeployEntry returns the per-host entry a vm deploy's writers update: the existing entry under
// deployName (the deploy IDENTITY, the same string the tree/config/CLI use — no `vm:` prefix, no dot
// sanitization), or a fresh one, with Target "vm" and the `vm:` cross-ref set. Every vm writer —
// the state persist and the publication realization — builds its entry here, so an entry is a
// well-formed vm deploy node however it was first written: an entry with only `from:` would load
// as a pod and fail the box-required check. The explicit vmEntity is the canonical mapping the
// caller resolved (e.g. check-k3s-vm → k3s-vm); an empty vmEntity leaves the existing entry.From
// untouched (never clobber a known cross-ref), so teardown can always resolve a deploy-keyed entry
// back to its VM entity. The caller stores the returned entry.
func VmDeployEntry(dc *DeployConfig, deployName, vmEntity string) DeployNode {
	entry := dc.Deploy[deployName]
	entry.Target = "vm"
	if vmEntity != "" {
		entry.From = vmEntity
	}
	return entry
}

func saveVmStateInto(dc *DeployConfig, deployName, vmEntity string, state *spec.VmDeployState) {
	// The per-host entry is keyed by the deploy IDENTITY (the same string the
	// tree/config/CLI use) — no `vm:` prefix, no dot sanitization. The VM ENTITY
	// the deploy targets is carried SEPARATELY in the entry's `vm:` cross-ref
	// (entry.From), so teardown resolves the entity from the entry, never from a
	// lossy key transform.
	entry := VmDeployEntry(dc, deployName, vmEntity)
	// Ephemeral-registration ordering contract (RCA #7, FINAL/K5 unit 6a, live-probe-caught):
	// registerEphemeralIfMarked persists .VmState.Ephemeral under THIS SAME canonical key BEFORE
	// `charly vm create`'s own state writes run (e.g. a publication persist) — RCA #6's key
	// unification made this THE common case (the two writers never collided before, since
	// Writer B's now-eliminated dual key hid the interaction). A caller's `state` here is NEVER
	// told about ephemeral registration (a SEPARATE concern candy/plugin-fleet's ephemeral family
	// owns), so a wholesale `entry.VmState = state` would silently ERASE a just-registered
	// ephemeral block whenever the incoming state carries none. PRESERVE it explicitly — this is
	// NOT a general deep-merge; every OTHER VmState field is still a full overwrite, exactly as
	// before.
	var priorEphemeral *spec.EphemeralRuntime
	if entry.VmState != nil {
		priorEphemeral = entry.VmState.Ephemeral
	}
	entry.VmState = state
	if entry.VmState != nil && entry.VmState.Ephemeral == nil && priorEphemeral != nil {
		entry.VmState.Ephemeral = priorEphemeral
	}
	dc.Deploy[deployName] = entry

	// Legacy overylay-data cutover (one-touch, the pattern the retired
	// PruneStaleVmDottedTwin used): a pre-cutover overlay keyed THIS deploy's
	// per-host state under the dashed "vm:"+VmDomainIdentity(identity) canonical key.
	// Nothing writes that key now, and the identity-keyed lookups
	// (VmStateFromDeployConfig) can never read it, so it would sit
	// orphaned — a stale duplicate carrying an old instance-id. Drop it on
	// the next write for this identity: the identity entry above is now canonical. The
	// old WRITE was also the one that left raw dotted twins; those already share the
	// NEW identity key's shape, so re-writing at the identity key overwrites them.
	if legacy := "vm:" + spec.VmDomainIdentity(deployName); legacy != deployName {
		delete(dc.Deploy, legacy)
	}
}

// RemoveVmDeployEntry strips deploy.<deployName> from charly.yml. save is the SAME injected
// node-form persist callback SaveVmDeployState takes — see this file's header — and the
// load→decide→write runs under the SAME MutateDeployConfig lock hold. read is the SAME
// reader-callback SaveVmDeployState takes (nil → DeployStateHost-backed LoadDeployConfig; a plugin
// caller injects its own loader-backed reader).
func RemoveVmDeployEntry(deployName string, save func(*DeployConfig) error, read func() (*DeployConfig, error), ctx context.Context) error {
	loadBase := read
	if loadBase == nil {
		loadBase = func() (*DeployConfig, error) { return LoadDeployConfig(ctx) }
	}
	_, err := MutateDeployConfig(loadBase, save, func(dc *DeployConfig) (bool, error) {
		return removeVmEntriesFrom(dc, deployName), nil
	}, ctx)
	return err
}

// removeVmEntriesFrom applies the vm-entry removal to a FRESH overlay read under the deploy-config
// lock, reporting whether anything changed (false skips the write). Split out for the same reason
// saveVmStateInto is: MutateDeployConfig takes a function over fresh state.
func removeVmEntriesFrom(dc *DeployConfig, deployName string) bool {
	keys := VmDeployEntryKeys(dc, deployName)
	if len(keys) == 0 {
		return false
	}
	// Destroying the VM invalidates only the RUNTIME state (vm_state). Clear
	// that, but PRESERVE every operator-authored per-host field (preemptible,
	// env, tunnel, port, security, add_candy, install_opts, …) so a
	// destroy→create cycle — which is exactly what `charly update <vm>` does
	// (the vm lifecycle hook's Rebuild shells `charly vm destroy` then `charly vm create`) —
	// never silently drops local config. (This is the root cause of the lost
	// `preemptible: {holds: [nvidia-gpu]}` on the operator workstation.)
	//
	// If, after clearing vm_state, the entry carries NOTHING operator-authored
	// beyond the fields SaveVmDeployState auto-sets (target: vm + vm:), it was a
	// pure auto-created VM-state record — e.g. a disposable check-bed VM — so
	// delete it entirely (such entries must not accumulate; that's why
	// destroy cleaned up the entry in the first place). Otherwise keep the
	// now-stateless entry so its operator config survives.
	for _, key := range keys {
		entry := dc.Deploy[key]
		entry.VmState = nil
		if IsAutoVmDeployEntry(entry) {
			delete(dc.Deploy, key)
		} else {
			dc.Deploy[key] = entry
		}
	}
	return true
}
