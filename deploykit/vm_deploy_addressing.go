package deploykit

import (
	"context"
	"fmt"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// vm_deploy_addressing.go — the DeployConfig-shaped VM deploy-state helpers (FLOOR-SLIM Unit 3,
// relocated from charly/vm_deploy_state.go): each one is PURE over an already-loaded *DeployConfig
// / *spec.ResolvedVm, touching no LoadUnified and no charly-core type. They stay in deploykit
// (rather than vmshared) because they operate on deploykit's OWN DeployConfig type — vmshared
// cannot import deploykit (deploykit already imports vmshared; the reverse is a cycle). The WRITE
// path (SaveVmDeployState/RemoveVmDeployEntry, vm_deploy_state.go — F6 vm-lifecycle move,
// coneB-vmlifecycle) now lives in THIS SAME package and calls these directly; only the two
// genuinely host-resident primitives it needs (the process-shared flock + the
// pluginPrimaries-registry-coupled marshal callback) stay charly-core, injected as callbacks.

// ResolveVmSshPublication realizes a VM deployment's `ssh` publication (D-PUB-1..3) from the
// loaded deploy state: its authored `publish: {ssh: …}` when present, otherwise a derived port,
// through the one resolver, reusing the deployment's own prior record. The deploy state is keyed
// by the deploy IDENTITY (vmName), the same string the tree/config/CLI use.
func ResolveVmSshPublication(dc *DeployConfig, vmName string) (spec.PublicationRecord, error) {
	publish := map[string]spec.Publication{"ssh": {Address: "127.0.0.1"}}
	if entry, ok := dc.LookupKey(vmName); ok {
		if p, authored := entry.Publish["ssh"]; authored {
			publish["ssh"] = p
		}
	}
	got, err := ResolveDeployPublications(dc, vmName, publish, map[string]spec.Endpoint{"ssh": kit.VmSshEndpoint})
	if err != nil {
		return spec.PublicationRecord{}, err
	}
	return got["ssh"], nil
}

// VmSshPublication is ResolveVmSshPublication over the host's deploy state. An out-of-process
// plugin never holds that state (LoadDeployConfigForRead is nil there), so it refuses rather than
// invent a port: such a plugin receives the realized record through its seam input
// (LifecyclePrepareInput.publication).
func VmSshPublication(ctx context.Context, vmName string) (spec.PublicationRecord, error) {
	cfg := LoadDeployConfigForRead("charly vm ssh publication", ctx)
	if cfg == nil {
		return spec.PublicationRecord{}, fmt.Errorf("vm %s: no deploy state in this process; the ssh publication comes from the host (LifecyclePrepareInput.publication)", vmName)
	}
	return ResolveVmSshPublication(cfg, vmName)
}

// VmDeployEntryKeys resolves the per-host charly.yml deploy key(s) a VM teardown for deployName
// targets: the deploy IDENTITY key (a VM deploy is keyed by its identity like every other
// substrate), plus — for the DIRECT `charly vm destroy <entity>` path, whose argument is the VM
// ENTITY not a deploy identity — every deploy whose `vm:` cross-ref names that entity. Domain
// identities are unique and never equal an entity a sibling shares, so the From-scan cannot
// over-match sibling beds during a deploy teardown.
func VmDeployEntryKeys(dc *DeployConfig, deployName string) []string {
	var keys []string
	seen := map[string]bool{}
	add := func(k string) {
		if seen[k] {
			return
		}
		if _, ok := dc.Deploy[k]; ok {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	add(deployName)
	// The From-scan applies ONLY to the direct `charly vm destroy` path, whose argument is the
	// `vm:<entity>` ADDRESSING form (plugin-vm builds "vm:"+domainID). A deploy-identity teardown
	// passes a plain identity (no `vm:` prefix) and takes the literal-key path ONLY, so an
	// identity that happens to equal another entry's `vm:` cross-ref can never over-match and
	// delete that sibling's entry. Gating on the prefix makes this comment true of the code.
	if entity, ok := strings.CutPrefix(deployName, "vm:"); ok {
		for key, entry := range dc.Deploy {
			if entry.From == entity {
				add(key)
			}
		}
	}
	return keys
}
