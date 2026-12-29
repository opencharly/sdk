package kit

import (
	"context"
	"testing"

	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/spec"
)

// TestClassifyContainerInfraFailure drives the named signature table. A podman
// container-SETUP failure (the verbatim podman error, exit-125, the store-churn signatures) is
// classified INFRA, while a GENUINE in-container "command not found" (bash ran, the command
// is absent) is NOT — it stays an ordinary check result.
func TestClassifyContainerInfraFailure(t *testing.T) {
	// A verbatim podman container-setup error.
	const podmanSetupStderr = "Error: creating temporary passwd file for container " +
		"abc123: container abc123: ...\nCleaning up container: unmounting container abc123"

	infra := []struct {
		name   string
		exit   int
		stderr string
	}{
		{"podman passwd-file setup race (exit 127)", 127, podmanSetupStderr},
		{"podman own error exit 125 (any stderr)", 125, "whatever"},
		{"unmounting-container cleanup", 137, "Cleaning up container: unmounting container xyz"},
		{"error creating container", 126, "Error: error creating container storage: ..."},
		{"overlay mount failure", 127, "Error: error mounting storage for container: ..."},
		{"layer not known (build+prune race)", 125, "layer not known"},
		{"image not known (prune between resolve+mount)", 127, "locating image with ID: image not known"},
		{"store sqlite write-lock", 125, "Error: beginning transaction: database is locked"},
		{"OCI runtime could not exec", 127, "Error: OCI runtime attempted to invoke a command that was not found"},
	}
	for _, tc := range infra {
		t.Run("infra/"+tc.name, func(t *testing.T) {
			sig, ok := ClassifyContainerInfraFailure(tc.exit, tc.stderr)
			if !ok {
				t.Fatalf("exit=%d stderr=%q: want INFRA classification, got none", tc.exit, tc.stderr)
			}
			if sig == "" {
				t.Errorf("classified infra but returned an empty signature (annotation must be non-empty)")
			}
		})
	}

	notInfra := []struct {
		name   string
		exit   int
		stderr string
	}{
		{"genuine in-container command not found (bash ran)", 127, "bash: line 1: nonesuch: command not found"},
		{"genuine check assertion fail (test -f, file absent)", 1, ""},
		{"a user command's non-125 nonzero exit", 3, "usage: ..."},
		{"zero exit is never infra even with a scary stderr", 0, "creating temporary passwd file"},
	}
	for _, tc := range notInfra {
		t.Run("not-infra/"+tc.name, func(t *testing.T) {
			if sig, ok := ClassifyContainerInfraFailure(tc.exit, tc.stderr); ok {
				t.Fatalf("exit=%d stderr=%q: want NOT-infra (an authoritative check result), got infra %q",
					tc.exit, tc.stderr, sig)
			}
		})
	}
}

// TestRunWithRetry_DoesNotRetryContainerInfra proves the CLASSIFY-ONLY design: a
// container-setup infra failure is NOT retried: the probe runs exactly once and keeps its
// infra marker (→ the infra exit class), so infra events stay visible. Only
// the signal-kill class is retried: it is an infra INTERRUPTION, where re-running is correct.
func TestRunWithRetry_DoesNotRetryContainerInfra(t *testing.T) {
	calls := 0
	got := stepkit.RunWithRetry(context.Background(), &spec.Step{}, func() stepkit.CheckResult {
		calls++
		return stepkit.CheckResult{CheckResult: spec.CheckResult{Status: spec.StatusFail, Message: "execution error: " + ContainerInfraErrMarker +
			` ["creating temporary passwd file" (…)]: podman exit=127`}}
	})
	if calls != 1 {
		t.Fatalf("a container-setup infra failure must NOT be retried (classify-only keeps residual infra events loud); got %d calls", calls)
	}
	if got.Status != spec.StatusFail || !IsContainerInfraResult(got.Message) {
		t.Fatalf("the infra marker must survive to the exit mapping (→ infra exit class); status=%v msg=%q", got.Status, got.Message)
	}
}
