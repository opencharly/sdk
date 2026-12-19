package kit

import (
	"context"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The changed path executed live: a REAL local engine command that outlives its bound.
// The message must name the absent signal and the pid that was alive at the bound, the
// process group must be gone afterwards, and the whole thing must return promptly — the
// seam makes the never-hang provable without waiting for a production bound.
func TestRunEngineCommand_BoundFiresNamesTheAbsentSignalAndLeavesNothingRunning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	began := time.Now()
	_, err := runEngineCommand(ctx, "sleep", "30")
	elapsed := time.Since(began)
	if err == nil {
		t.Fatal("a command outliving its bound must return an error")
	}
	if elapsed > 10*time.Second {
		t.Fatalf("the bound must fire promptly, took %s", elapsed)
	}
	msg := err.Error()
	for _, want := range []string{"never-hang bound", "no progress observed for", "was still alive"} {
		if !strings.Contains(msg, want) {
			t.Errorf("killed engine command message does not name %q:\n%s", want, msg)
		}
	}
	pid := pidFromMessage(t, msg)
	if pid <= 0 {
		t.Fatalf("the message must name the pid it read:\n%s", msg)
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Errorf("process group of pid %d survived the bound", pid)
	}
}

// pidFromMessage extracts the pid the annotation named, so the test asserts about the
// process the MESSAGE describes rather than about a number it assumes.
func pidFromMessage(t *testing.T, msg string) int {
	t.Helper()
	i := strings.Index(msg, "(pid ")
	if i < 0 {
		return 0
	}
	rest := msg[i+len("(pid "):]
	j := strings.IndexAny(rest, ") ")
	if j < 0 {
		return 0
	}
	pid := 0
	for _, r := range rest[:j] {
		if r < '0' || r > '9' {
			return 0
		}
		pid = pid*10 + int(r-'0')
	}
	return pid
}
