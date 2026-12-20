package stepkit

import (
	"context"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestRunWithRetryStall: a check that never passes ends after its first try and stall: more.
func TestRunWithRetryStall(t *testing.T) {
	tries := 0
	step := &spec.Step{Check: "c", Retry: &spec.Retry{Stall: 2, Interval: "1ms"}}
	got := RunWithRetry(context.Background(), step, func() CheckResult {
		tries++
		return CheckResult{CheckResult: spec.CheckResult{Status: spec.StatusFail}}
	})
	if tries != 3 || got.Status != spec.StatusFail || got.Attempts != 3 {
		t.Fatalf("tries = %d, result = %+v; want 3 tries and fail", tries, got.CheckResult)
	}
}
