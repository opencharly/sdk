package deploykit

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/vmshared"
	"github.com/opencharly/spec/spec"
)

// vm_deploy_state_test.go — ported from charly/vm_deploy_state_test.go (F6 vm-lifecycle move,
// coneB-vmlifecycle): SaveVmDeployState/RemoveVmDeployEntry moved here, so their coverage moves
// with them. deploykit's own test binary has no charly/LoadUnified available (DeployStateHost is a
// charly-process-only registration — see deploy_file.go's own header), so these tests stub
// LoadUnifiedDeployConfig with an in-memory *DeployConfig instead of a real per-host overlay file:
// the stub returns the SAME live object on every call, so in-place mutations "persist" across
// SaveVmDeployState/RemoveVmDeployEntry calls exactly like a real file would, without needing a
// real marshal/parse round-trip (that fidelity is already covered by TestSaveDeployConfig_RoundTrip
// + charly's own marshalDeployNode tests). The lock-serialization test uses a REAL
// kit.AcquireFileLock over a temp path — the same production primitive — so the concurrency
// property under test (the lock actually prevents the lost-update race) is genuine, not simulated.

// newFakeVmDeployStateHost registers an in-memory DeployStateHost stub and returns the save
// callback SaveVmDeployState/RemoveVmDeployEntry take. It also points the deploy-config path at a
// fresh temp file (kit.DeployConfigEnv), so the flock MutateDeployConfig derives from that path is
// a REAL kit.AcquireFileLock over an isolated location — the lock-serialization tests exercise the
// genuine OS-level primitive, not a fake, and never touch the operator's own overlay lock.
func newFakeVmDeployStateHost(t *testing.T) (save func(*DeployConfig) error) {
	t.Helper()
	t.Setenv(kit.DeployConfigEnv, filepath.Join(t.TempDir(), "charly.yml"))
	state := &DeployConfig{Deploy: map[string]DeployNode{}}
	// Guards each INDIVIDUAL read and save — the atomicity a real file gives for free, and what
	// keeps the concurrency tests clean under -race (which cannot see happens-before through an OS
	// flock). It does NOT span read→modify→save: that is the flock's job, and the property the
	// concurrency test exercises.
	var mu sync.Mutex
	prev := DeployStateHost
	RegisterDeployStateHost(&StateHostMechanisms{
		LoadUnifiedDeployConfig: func(configDir string) (*DeployConfig, error) {
			mu.Lock()
			defer mu.Unlock()
			return state, nil
		},
	})
	t.Cleanup(func() { DeployStateHost = prev })

	save = func(dc *DeployConfig) error {
		mu.Lock()
		defer mu.Unlock()
		state = dc
		return nil
	}
	return save
}

// TestSaveVmDeployState_ConcurrentWritersAllSurvive proves SaveVmDeployState's load→modify→save
// cycle is serialized through the shared deploy-config flock — without it, concurrent writers (parallel
// `charly vm create` persist-auto-port, or a vm-create racing a `charly deploy add vm:<name>`)
// load→modify→save the same config and silently drop each other's entry.
func TestSaveVmDeployState_ConcurrentWritersAllSurvive(t *testing.T) {
	save := newFakeVmDeployStateHost(t)

	const n = 12
	var wg sync.WaitGroup
	wg.Add(n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("eval-vm-%02d", i)
			errs[i] = SaveVmDeployState(name, "", &spec.VmDeployState{InstanceID: strconv.Itoa(3000 + i), Backend: "auto"}, save, nil, context.Background())
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d failed: %v", i, err)
		}
	}

	dc, err := LoadDeployConfig(context.Background())
	if err != nil {
		t.Fatalf("final load: %v", err)
	}
	if dc == nil || dc.Deploy == nil {
		t.Fatal("no config persisted")
	}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("eval-vm-%02d", i)
		entry, ok := dc.Deploy[name]
		if !ok {
			t.Errorf("entry %q was lost — concurrent write race (lock not serializing)", name)
			continue
		}
		if entry.VmState == nil || entry.VmState.InstanceID != strconv.Itoa(3000+i) {
			t.Errorf("entry %q has wrong vm_state: %+v", name, entry.VmState)
		}
	}
}

// A single write round-trips, and the lock is released afterward (a second blocking write
// completes rather than self-deadlocking) — guards the acquire/defer-release balance.
func TestSaveVmDeployState_LockReleasedBetweenCalls(t *testing.T) {
	save := newFakeVmDeployStateHost(t)

	if err := SaveVmDeployState("eval-vm-one", "", &spec.VmDeployState{InstanceID: "2201"}, save, nil, context.Background()); err != nil {
		t.Fatalf("first write: %v", err)
	}
	// If the first call leaked the lock, this blocking acquire inside the second call would hang
	// the test (a self-deadlock surfaces as a timeout, never a silent pass).
	if err := SaveVmDeployState("eval-vm-two", "", &spec.VmDeployState{InstanceID: "2202"}, save, nil, context.Background()); err != nil {
		t.Fatalf("second write (lock not released?): %v", err)
	}
	dc, err := LoadDeployConfig(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, ok := dc.Deploy["eval-vm-one"]; !ok {
		t.Error("eval-vm-one lost across the second write")
	}
	if _, ok := dc.Deploy["eval-vm-two"]; !ok {
		t.Error("eval-vm-two not persisted")
	}
}

// TestRemoveVmDeployEntry_RemovesDeployKeyedBedEntry exercises the entity From-scan in
// VmDeployEntryKeys: a kind:check VM bed (e.g. check-k3s-vm) writes its vm_state under the DEPLOY
// IDENTITY (check-k3s-vm) cross-referencing the VM ENTITY (k3s-vm). The scan lets the DIRECT
// `charly vm destroy k3s-vm` path (which passes the ENTITY, not a deploy identity) still resolve
// the deploy-keyed entry via that cross-ref — an exact-key delete on the entity alone would miss it
// and leak it. The From-scan must not over-match an UNRELATED deploy (check-other-vm, From=other-vm).
func TestRemoveVmDeployEntry_RemovesDeployKeyedBedEntry(t *testing.T) {
	save := newFakeVmDeployStateHost(t)

	// Seed through the REAL write path under the deploy/bed IDENTITY (dctx.Name) with the resolved VM
	// entity — exactly how the vm lifecycle hook PrepareVenue persists it.
	if err := SaveVmDeployState("check-k3s-vm", "k3s-vm", &spec.VmDeployState{InstanceID: "40161", Backend: "auto"}, save, nil, context.Background()); err != nil {
		t.Fatalf("seed write: %v", err)
	}
	// An UNRELATED VM deploy that must survive the k3s-vm teardown (no over-match).
	if err := SaveVmDeployState("check-other-vm", "other-vm", &spec.VmDeployState{InstanceID: "40162", Backend: "auto"}, save, nil, context.Background()); err != nil {
		t.Fatalf("seed unrelated: %v", err)
	}

	dc, err := LoadDeployConfig(context.Background())
	if err != nil {
		t.Fatalf("reload after seed: %v", err)
	}
	seeded, ok := dc.Deploy["check-k3s-vm"]
	if !ok {
		t.Fatal("seed did not write the check-k3s-vm deploy entry")
	}
	if seeded.From != "k3s-vm" {
		t.Fatalf("seed entry missing vm: cross-ref (teardown linkage): got %q", seeded.From)
	}

	// The DIRECT `charly vm destroy` path reaches RemoveVmDeployEntry with the `vm:<entity>`
	// ADDRESSING form — NOT the deploy identity the entry was written under. The From-scan
	// bridges the gap only for that prefixed form.
	if err := RemoveVmDeployEntry("vm:k3s-vm", save, nil, context.Background()); err != nil {
		t.Fatalf("RemoveVmDeployEntry: %v", err)
	}

	got, err := LoadDeployConfig(context.Background())
	if err != nil {
		t.Fatalf("reload after teardown: %v", err)
	}
	if got == nil || got.Deploy == nil {
		t.Fatal("config vanished entirely")
	}
	if _, leaked := got.Deploy["check-k3s-vm"]; leaked {
		t.Error("deploy-keyed bed entry check-k3s-vm leaked after teardown (key-mismatch bug)")
	}
	if _, survived := got.Deploy["check-other-vm"]; !survived {
		t.Error("unrelated deploy check-other-vm was wrongly removed (over-match)")
	}
}

// TestSaveVmDeployState_NamespacedIdentityKeyRoundTrips pins that a namespaced deploy's vm_state is
// keyed by its dotted IDENTITY (the same string the tree/config/CLI use) and round-trips — dots are
// legal in the key, so no `vm:<dashed>` projection and no dotted-twin self-heal are needed.
func TestSaveVmDeployState_NamespacedIdentityKeyRoundTrips(t *testing.T) {
	save := newFakeVmDeployStateHost(t)

	const identity = "charly.check-k3s-vm"
	if err := SaveVmDeployState(identity, "k3s-vm", &spec.VmDeployState{InstanceID: "33799"}, save, nil, context.Background()); err != nil {
		t.Fatalf("write: %v", err)
	}

	dc, err := LoadDeployConfig(context.Background())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	entry, ok := dc.Deploy[identity]
	if !ok {
		t.Fatalf("entry not keyed by the identity %q; keys=%v", identity, keysOfDeploy(dc.Deploy))
	}
	if entry.VmState == nil || entry.VmState.InstanceID != "33799" {
		t.Errorf("entry wrong after round-trip: %+v", entry)
	}
	if entry.From != "k3s-vm" {
		t.Errorf("entity cross-ref From = %q, want k3s-vm", entry.From)
	}
}

// TestSaveVmDeployState_PrunesLegacyDashedCanonicalKey pins the legacy-DATA cutover: a
// pre-cutover overlay keyed the same deploy's per-host state under the DASHED
// "vm:"+VmDomainIdentity(identity) canonical key. The identity-keyed write must drop that
// orphan on the next write (it can never be read again) without touching unrelated entries.
func TestSaveVmDeployState_PrunesLegacyDashedCanonicalKey(t *testing.T) {
	save := newFakeVmDeployStateHost(t)

	const identity = "charly.check-k3s-vm"
	const legacy = "vm:charly-check-k3s-vm" // "vm:" + VmDomainIdentity("charly.check-k3s-vm")
	if identity == legacy || spec.VmDomainIdentity(identity) != "charly-check-k3s-vm" {
		t.Fatalf("test assumption broken: legacy key derivation for %q", identity)
	}
	// Seed a pre-cutover overlay: the old canonical (dashed) key + an unrelated deploy.
	if err := save(&DeployConfig{Deploy: map[string]DeployNode{
		legacy:         {Target: "vm", From: "k3s-vm", VmState: &spec.VmDeployState{InstanceID: "33799"}},
		"other-deploy": {Image: "x"},
	}}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := SaveVmDeployState(identity, "k3s-vm", &spec.VmDeployState{InstanceID: "33799"}, save, nil, context.Background()); err != nil {
		t.Fatalf("write: %v", err)
	}
	dc, err := LoadDeployConfig(context.Background())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if _, ok := dc.Deploy[legacy]; ok {
		t.Errorf("legacy dashed key %q survived the identity write; keys=%v", legacy, keysOfDeploy(dc.Deploy))
	}
	if _, ok := dc.Deploy[identity]; !ok {
		t.Errorf("identity %q missing after write; keys=%v", identity, keysOfDeploy(dc.Deploy))
	}
	if _, ok := dc.Deploy["other-deploy"]; !ok {
		t.Errorf("unrelated deploy was pruned; keys=%v", keysOfDeploy(dc.Deploy))
	}
}

func keysOfDeploy(m map[string]DeployNode) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestSaveVmDeployState_PreservesEphemeralOnSubsequentWrite is the regression test for the
// FINAL/K5 unit 6a RCA #7 live-probe-caught bug: registerEphemeralIfMarked (candy/plugin-fleet's
// ephemeral family) persists .VmState.Ephemeral under the canonical deploy-IDENTITY key BEFORE
// `charly vm create`'s own state writes (e.g. a publication persist) run — RCA #6's key
// unification made this the COMMON ordering (the two writers never collided on separate keys
// before). A naive wholesale `entry.VmState = state` would silently ERASE the just-registered
// Ephemeral block, since the vm-create caller's state is never told about ephemeral registration.
func TestSaveVmDeployState_PreservesEphemeralOnSubsequentWrite(t *testing.T) {
	save := newFakeVmDeployStateHost(t)

	const key = "check-sidecar-pod.check-sidecar-pod-ephvm"

	// Step 1: the ephemeral registration write (mirrors persistEphemeralRuntime — seeds
	// Target/From + an Ephemeral block, the FIRST write to a fresh overlay).
	if err := save(&DeployConfig{Deploy: map[string]DeployNode{
		key: {
			Target: "vm",
			From:   "eval-vm",
			VmState: &spec.VmDeployState{
				Ephemeral: &spec.EphemeralRuntime{ID: "abc123", Status: "active", DeployAddress: "check-sidecar-pod.check-sidecar-pod-ephvm"},
			},
		},
	}}); err != nil {
		t.Fatalf("seeding ephemeral-registered overlay: %v", err)
	}

	// Step 2: `charly vm create`'s own state write — the SAME key, a state that knows NOTHING
	// about the ephemeral block (this is the exact shape vm_create_orchestrate.go constructs).
	if err := SaveVmDeployState(key, "eval-vm", &spec.VmDeployState{InstanceID: "41897", Backend: "auto"}, save, nil, context.Background()); err != nil {
		t.Fatalf("vm-create state write: %v", err)
	}

	dc, err := LoadDeployConfig(context.Background())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	entry, ok := dc.Deploy[key]
	if !ok {
		t.Fatal("canonical entry vanished")
	}
	if entry.VmState == nil {
		t.Fatal("VmState vanished entirely")
	}
	if entry.VmState.InstanceID != "41897" {
		t.Errorf("InstanceID = %q, want 41897 (the vm-create write's own field)", entry.VmState.InstanceID)
	}
	if entry.VmState.Ephemeral == nil {
		t.Fatal("Ephemeral block was ERASED by the subsequent vm-create write — the RCA #7 bug")
	}
	if entry.VmState.Ephemeral.ID != "abc123" {
		t.Errorf("Ephemeral.ID = %q, want \"abc123\" (preserved from the register-time write)", entry.VmState.Ephemeral.ID)
	}
}

// TestSaveVmDeployState_ReverseOrderingRoundTrips double-checks the REVERSE ordering (vm-create's
// state write lands FIRST, ephemeral registration SECOND) still round-trips correctly —
// persistEphemeralRuntime's own logic (candy/plugin-fleet/ephemeral.go) reads the EXISTING
// node.VmState and only sets .Ephemeral on it, never wholesale-replacing, so this direction was
// never at risk — this test documents and locks that in from the SaveVmDeployState side.
func TestSaveVmDeployState_ReverseOrderingRoundTrips(t *testing.T) {
	save := newFakeVmDeployStateHost(t)

	const key = "reverse-order-vm"

	// vm-create writes FIRST — no ephemeral knowledge yet.
	if err := SaveVmDeployState(key, "eval-vm", &spec.VmDeployState{InstanceID: "50001"}, save, nil, context.Background()); err != nil {
		t.Fatalf("vm-create state write: %v", err)
	}
	// A SECOND SaveVmDeployState call carrying an Ephemeral block (mirrors what
	// persistEphemeralRuntime effectively produces when it runs after vm-create: it reads the
	// EXISTING entry, so the passed-in state already contains the merged prior fields).
	if err := SaveVmDeployState(key, "eval-vm", &spec.VmDeployState{InstanceID: "50001", Ephemeral: &spec.EphemeralRuntime{ID: "xyz789", Status: "active"}}, save, nil, context.Background()); err != nil {
		t.Fatalf("ephemeral-carrying write: %v", err)
	}

	dc, err := LoadDeployConfig(context.Background())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	entry, ok := dc.Deploy[key]
	if !ok || entry.VmState == nil {
		t.Fatal("canonical entry missing")
	}
	if entry.VmState.InstanceID != "50001" {
		t.Errorf("InstanceID = %q, want 50001", entry.VmState.InstanceID)
	}
	if entry.VmState.Ephemeral == nil || entry.VmState.Ephemeral.ID != "xyz789" {
		t.Errorf("Ephemeral = %+v, want ID=xyz789", entry.VmState.Ephemeral)
	}
}

// TestSplitVmAddress_LedgerIdentityRegression is the regression test for the FINAL/K5 unit 6a
// RCA #9 live-probe-caught bug: `deploy del vm:<dotted-name>` silently no-op'd because
// ComputeDeployID hashes the deploy name VERBATIM, and the raw "vm:"-prefixed CLI form hashed to a
// COMPLETELY DIFFERENT ID than the plain form the add-time tree walk records in the ledger
// (verified live: 6413f8070aaa6087 vs d81fff596411fea4 for the exact same logical deployment).
// Proves vmshared.SplitVmAddress's stripped form produces the IDENTICAL deployID as the plain
// add-time form -- the invariant hostBuildDeployNodeDelDispatch relies on. Lives here rather
// than sdk/vmshared (SplitVmAddress's own package)
// because it exercises the ComputeDeployID interaction specifically — vmshared cannot import
// deploykit (deploykit already imports vmshared; the reverse would cycle).
func TestSplitVmAddress_LedgerIdentityRegression(t *testing.T) {
	const addTimeName = "check-sidecar-pod.check-sidecar-pod-ephvm"
	const delTimeAddress = "vm:check-sidecar-pod.check-sidecar-pod-ephvm"

	addID := ComputeDeployID(addTimeName, nil, nil)

	// The BUG, preserved as a documented negative case: computing the ID from the raw,
	// unstripped CLI address produces a DIFFERENT id than the ledger was recorded under.
	buggyDelID := ComputeDeployID(delTimeAddress, nil, nil)
	if buggyDelID == addID {
		t.Fatalf("test assumption broken: the raw prefixed form no longer collides differently (got %q == %q) — re-verify ComputeDeployID's contract before trusting this regression test", buggyDelID, addID)
	}

	// THE FIX: strip via vmshared.SplitVmAddress before computing the ID — must match the
	// add-time ID.
	plain, isVm := vmshared.SplitVmAddress(delTimeAddress)
	if !isVm {
		t.Fatal("vmshared.SplitVmAddress did not recognize the vm: prefix")
	}
	fixedDelID := ComputeDeployID(plain, nil, nil)
	if fixedDelID != addID {
		t.Errorf("ComputeDeployID(vmshared.SplitVmAddress(%q)) = %q, want %q (the add-time ID) — the ledger record would still be unreachable from the del path", delTimeAddress, fixedDelID, addID)
	}
}

// TestVmDeployEntry proves the one vm-entry constructor: a fresh entry and an existing one both come
// back as a vm node (Target "vm") carrying the vm cross-ref, an empty entity never clobbers a known
// one, and the entry's other fields survive. An entry written with only `from:` loads as a pod and
// fails the box-required check — the check-substrate bed's deploy-add failure this closes.
func TestVmDeployEntry(t *testing.T) {
	dc := &DeployConfig{Deploy: map[string]DeployNode{
		"known": {From: "k3s-vm", VmState: &spec.VmDeployState{InstanceID: "i-1"}},
	}}
	if e := VmDeployEntry(dc, "fresh", "eval-vm"); e.Target != "vm" || e.From != "eval-vm" {
		t.Fatalf("fresh entry = %+v, want target vm from eval-vm", e)
	}
	e := VmDeployEntry(dc, "known", "")
	if e.Target != "vm" || e.From != "k3s-vm" || e.VmState == nil || e.VmState.InstanceID != "i-1" {
		t.Fatalf("existing entry = %+v, want target vm, from k3s-vm kept, state kept", e)
	}
	dc.Deploy["fresh"] = VmDeployEntry(dc, "fresh", "eval-vm")
	if err := spec.ValidateDeployRequiresBox(dc.Deploy); err != nil {
		t.Fatalf("a vm entry must not be held to the pod box requirement: %v", err)
	}
}
