package deploykit

import (
	"testing"

	"github.com/opencharly/sdk/vmshared"
)

// vm_deploy_state_test.go — the VM deployment-state tests.

// TestSplitVmAddress_LedgerIdentityRegression:
// ComputeDeployID hashes the deploy name VERBATIM, and the raw "vm:"-prefixed CLI form hashes to a
// COMPLETELY DIFFERENT ID than the plain form the add-time tree walk records in the ledger, so
// `deploy del vm:<dotted-name>` would do nothing with it. Proves vmshared.SplitVmAddress's stripped form produces the IDENTICAL deployID as the plain
// add-time form -- the invariant hostBuildDeployNodeDelDispatch relies on. Lives here rather
// than sdk/vmshared (SplitVmAddress's own package)
// because it exercises the ComputeDeployID interaction specifically — vmshared cannot import
// deploykit (deploykit already imports vmshared; the reverse would cycle).
func TestSplitVmAddress_LedgerIdentityRegression(t *testing.T) {
	const addTimeName = "check-sidecar-pod.check-sidecar-pod-ephvm"
	const delTimeAddress = "vm:check-sidecar-pod.check-sidecar-pod-ephvm"

	addID := ComputeDeployID(addTimeName, nil, nil)

	// The negative case: computing the ID from the raw,
	// unstripped CLI address produces a DIFFERENT id than the ledger was recorded under.
	buggyDelID := ComputeDeployID(delTimeAddress, nil, nil)
	if buggyDelID == addID {
		t.Fatalf("test assumption broken: the raw prefixed form no longer collides differently (got %q == %q) — re-verify ComputeDeployID's contract before trusting this regression test", buggyDelID, addID)
	}

	// Stripped via vmshared.SplitVmAddress, it must match the add-time ID.
	plain, isVm := vmshared.SplitVmAddress(delTimeAddress)
	if !isVm {
		t.Fatal("vmshared.SplitVmAddress did not recognize the vm: prefix")
	}
	fixedDelID := ComputeDeployID(plain, nil, nil)
	if fixedDelID != addID {
		t.Errorf("ComputeDeployID(vmshared.SplitVmAddress(%q)) = %q, want %q (the add-time ID) — the ledger record would still be unreachable from the del path", delTimeAddress, fixedDelID, addID)
	}
}
