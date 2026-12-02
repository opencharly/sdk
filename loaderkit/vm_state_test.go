package loaderkit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// vm_state_test.go — the persisted-VmDeployState extraction (K-wave 2 cone R2 bank D: the
// config-resolve HostBuild seam's VmState leg moved here as VmStateFromDeployConfig +
// ResolveVmStateViaExecutor). The pure lookup is unit-tested directly; the executor-backed
// ResolveVmStateViaExecutor is exercised by the plugin callers' stub seams + the live VM beds.

func TestVmStateFromDeployConfig(t *testing.T) {
	// A present entry (keyed by the deploy IDENTITY) yields its VmState.
	dc := &spec.DeployConfig{Deploy: map[string]spec.DeployNode{
		"arch": {VmState: &spec.VmDeployState{SSHUser: "arch"}},
	}}
	if got := VmStateFromDeployConfig(dc, "arch"); got == nil || got.SSHUser != "arch" {
		t.Fatalf("VmStateFromDeployConfig(arch) = %+v, want SSHUser=arch", got)
	}
	// A namespaced identity is looked up verbatim — dots are legal in the key.
	dcns := &spec.DeployConfig{Deploy: map[string]spec.DeployNode{
		"charly.check-k3s-vm": {VmState: &spec.VmDeployState{SSHUser: "k3s"}},
	}}
	if got := VmStateFromDeployConfig(dcns, "charly.check-k3s-vm"); got == nil || got.SSHUser != "k3s" {
		t.Fatalf("VmStateFromDeployConfig(charly.check-k3s-vm) = %+v, want SSHUser=k3s", got)
	}
	// A missing identity degrades to nil.
	if got := VmStateFromDeployConfig(dc, "missing"); got != nil {
		t.Fatalf("VmStateFromDeployConfig(missing) = %+v, want nil", got)
	}
	// A nil DeployConfig (unreadable overlay) degrades to nil, not a panic.
	if got := VmStateFromDeployConfig(nil, "arch"); got != nil {
		t.Fatalf("VmStateFromDeployConfig(nil) = %+v, want nil", got)
	}
}
