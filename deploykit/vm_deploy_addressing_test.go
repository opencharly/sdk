package deploykit

import (
	"context"
	"github.com/opencharly/sdk/kit"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestResolveVmSshPublication: a VM's ssh is a publication like any endpoint (D-PUB-1). With no
// authored `ssh` entry it is derived inside port_range and stable across re-resolution; an
// authored pin wins; a pin another deployment holds is refused, naming it (D-PUB-2); and with no
// port_range the resolver refuses rather than invent a port.
func TestResolveVmSshPublication(t *testing.T) {
	dc := &DeployConfig{
		PortRange: &spec.PortRange{From: 41000, To: 41999},
		Deploy: map[string]DeployNode{
			"vm-a": {Target: "vm"},
			"vm-b": {Target: "vm", Publish: map[string]spec.Publication{"ssh": {Address: "127.0.0.1", Port: &spec.PublicationPort{Pinned: 2244}}}},
		},
	}
	a, err := ResolveVmSshPublication(dc, "vm-a")
	if err != nil || a.Mode != "derived" || a.Port < 41000 || a.Port > 41999 {
		t.Fatalf("derived: got %+v %v", a, err)
	}
	entry := dc.Deploy["vm-a"]
	entry.Publication = map[string]spec.PublicationRecord{"ssh": a}
	dc.Deploy["vm-a"] = entry
	if again, err := ResolveVmSshPublication(dc, "vm-a"); err != nil || again != a {
		t.Fatalf("re-resolution moved %+v -> %+v (%v)", a, again, err)
	}
	b, err := ResolveVmSshPublication(dc, "vm-b")
	if err != nil || b.Port != 2244 || b.Mode != "pinned" {
		t.Fatalf("pinned: got %+v %v", b, err)
	}
	dc.Deploy["vm-c"] = DeployNode{Target: "vm", Publish: map[string]spec.Publication{"ssh": {Address: "127.0.0.1", Port: &spec.PublicationPort{Pinned: a.Port}}}}
	if _, err := ResolveVmSshPublication(dc, "vm-c"); err == nil || !strings.Contains(err.Error(), "vm-a") {
		t.Fatalf("want a conflict naming vm-a, got %v", err)
	}
	if _, err := ResolveVmSshPublication(&DeployConfig{Deploy: map[string]DeployNode{}}, "vm-a"); err == nil {
		t.Fatal("want an error without port_range")
	}
}

// The nil-safety the 2026-09-06 check-live RCA required, for the publication form: a nil config,
// and a process with no readable deploy state (the out-of-process plugin case, where
// LoadDeployConfigForRead degrades to an EMPTY config), each refuse with an error naming
// port_range — never a nil-deref panic, and never an invented port.
func TestVmSshPublication_NoStateRefusesWithoutPanic(t *testing.T) {
	if _, err := ResolveVmSshPublication(nil, "some-vm"); err == nil || !strings.Contains(err.Error(), "port_range") {
		t.Fatalf("nil config: want a port_range refusal, got %v", err)
	}
	t.Setenv(kit.DeployConfigEnv, filepath.Join(t.TempDir(), "charly.yml"))
	if _, err := VmSshPublication(context.Background(), "some-vm"); err == nil || !strings.Contains(err.Error(), "port_range") {
		t.Fatalf("no deploy state: want a port_range refusal, got %v", err)
	}
}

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

	t.Run("unknown key resolves to nothing", func(t *testing.T) {
		if keys := VmDeployEntryKeys(dc, "nonexistent"); len(keys) != 0 {
			t.Errorf("VmDeployEntryKeys(nonexistent) = %v, want empty", keys)
		}
	})
}
