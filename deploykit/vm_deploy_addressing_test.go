package deploykit

import (
	"testing"
)

// vm_deploy_addressing_test.go — sdk-level coverage for the VM deploy-state helpers relocated out
// of charly/vm_deploy_state.go by FLOOR-SLIM Unit 3 (a pure *DeployConfig-shaped mechanism, not
// LoadUnified-coupled).

// TestVmDeployEntryKeys exercises the entity From-scan: a kind:check VM bed (e.g. check-k3s-vm)
// writes its vm_state under the DEPLOY IDENTITY (check-k3s-vm) cross-referencing the VM ENTITY
// (k3s-vm). The scan lets the DIRECT `charly vm destroy k3s-vm` path (which passes the ENTITY, not
// a deploy identity) still resolve the deploy-keyed entry via that cross-ref. The scan must not
// over-match an UNRELATED deploy.
func TestVmDeployEntryKeys(t *testing.T) {
	dc := &DeployConfig{Deploy: map[string]DeployNode{
		"check-k3s-vm":   {Target: "vm", From: "k3s-vm"},
		"check-other-vm": {Target: "vm", From: "other-vm"},
	}}

	t.Run("vm:-addressed entity resolves the deploy-keyed entry via the From cross-ref", func(t *testing.T) {
		keys := VmDeployEntryKeys(dc, "vm:k3s-vm")
		if len(keys) != 1 || keys[0] != "check-k3s-vm" {
			t.Errorf("VmDeployEntryKeys(vm:k3s-vm) = %v, want [check-k3s-vm]", keys)
		}
	})

	t.Run("deploy identity takes the literal-key path only (never the From-scan)", func(t *testing.T) {
		keys := VmDeployEntryKeys(dc, "check-k3s-vm")
		if len(keys) != 1 || keys[0] != "check-k3s-vm" {
			t.Errorf("VmDeployEntryKeys(check-k3s-vm) = %v, want [check-k3s-vm]", keys)
		}
	})

	t.Run("a deploy identity equal to ANOTHER entry's cross-ref does not over-match", func(t *testing.T) {
		// The over-match defect: a deploy whose IDENTITY happens to equal a sibling's `vm:`
		// cross-ref must NOT delete that sibling. The scan is gated on the `vm:` addressing
		// prefix, so a plain identity takes the literal-key path only.
		ov := &DeployConfig{Deploy: map[string]DeployNode{
			"k3s-vm":         {Target: "vm", From: "k3s-vm"}, // a deploy literally named k3s-vm
			"check-other-vm": {Target: "vm", From: "k3s-vm"}, // sibling whose vm: names k3s-vm
		}}
		keys := VmDeployEntryKeys(ov, "k3s-vm")
		if len(keys) != 1 || keys[0] != "k3s-vm" {
			t.Errorf("VmDeployEntryKeys(k3s-vm) = %v, want [k3s-vm] — must not over-match the sibling", keys)
		}
	})

	t.Run("a namespaced identity key is literal", func(t *testing.T) {
		nsdc := &DeployConfig{Deploy: map[string]DeployNode{
			"charly.check-k3s-vm": {Target: "vm", From: "k3s-vm"},
		}}
		keys := VmDeployEntryKeys(nsdc, "charly.check-k3s-vm")
		if len(keys) != 1 || keys[0] != "charly.check-k3s-vm" {
			t.Errorf("VmDeployEntryKeys(charly.check-k3s-vm) = %v, want [charly.check-k3s-vm]", keys)
		}
	})

	t.Run("another kind whose from: has the VM entity's name is no VM entry", func(t *testing.T) {
		others := &DeployConfig{Deploy: map[string]DeployNode{"check-vm": {Descent: vmDescent(), From: "arch"}}}
		for kind, descent := range nonVmDescents() {
			others.Deploy[kind] = DeployNode{Descent: descent, From: "arch"}
		}
		if keys := VmDeployEntryKeys(others, "vm:arch"); len(keys) != 1 || keys[0] != "check-vm" {
			t.Errorf("VmDeployEntryKeys(vm:arch) = %v, want [check-vm]", keys)
		}
	})

	t.Run("unknown key resolves to nothing", func(t *testing.T) {
		if keys := VmDeployEntryKeys(dc, "nonexistent"); len(keys) != 0 {
			t.Errorf("VmDeployEntryKeys(nonexistent) = %v, want empty", keys)
		}
	})
}
