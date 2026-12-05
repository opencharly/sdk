package kit

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An engine command that outlives its bound is asked to stop before it is ended (D-PROTO-8): it
// receives SIGTERM, so an engine that cleans up on TERM gets to, and the call still returns
// within the bound plus the grace.
func TestRunEngineCommand_AsksTheEngineToStopAtTheBound(t *testing.T) {
	dir := t.TempDir()
	engine := filepath.Join(dir, "engine")
	marker := filepath.Join(dir, "asked-to-stop")
	script := "#!/bin/sh\ntrap 'echo stop > \"" + marker + "\"; exit 0' TERM\nsleep 60 &\nwait $!\n"
	if err := os.WriteFile(engine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	began := time.Now()
	_, err := runEngineCommand(ctx, engine)
	if err == nil {
		t.Fatal("a command outliving its bound must return an error")
	}
	if took := time.Since(began); took > 12*time.Second {
		t.Fatalf("returned after %s; the bound plus the grace was exceeded", took)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the engine was never asked to stop (no SIGTERM before the kill): %v", err)
	}
}

// A descendant that leaves the command's process group and holds its output pipe cannot keep the
// call past its bound plus the grace: the output drain is bounded by the same grace. The escaped
// descendant runs on after the call (it is outside the group), and expires on its own.
func TestRunEngineCommand_ReturnsWhileAnEscapedDescendantHoldsThePipe(t *testing.T) {
	dir := t.TempDir()
	engine := filepath.Join(dir, "engine")
	script := "#!/bin/sh\nsetsid sleep 25 &\nsleep 60\n"
	if err := os.WriteFile(engine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	began := time.Now()
	if _, err := runEngineCommand(ctx, engine); err == nil {
		t.Fatal("a command outliving its bound must return an error")
	}
	if took := time.Since(began); took > 15*time.Second {
		t.Fatalf("returned after %s: an escaped descendant holding the pipe kept the call past its bound plus the grace", took)
	}
}
