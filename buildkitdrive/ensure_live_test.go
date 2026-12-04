package buildkitdrive

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/opencharly/spec/lock"
)

// Regression tests for opencharly/sdk#684: a failed readiness probe is not proof that no
// daemon runs. Before the fix, Ensure treated a slow probe or a done context as "no daemon",
// rewrote the LIVE daemon's record with the caller's options and tried to start a second
// daemon; the record then said max-parallelism=0 while the daemon ran at 4, and every later
// build failed with a false mismatch. Each test below FAILS on the pre-fix tree.

// slowFirstProbe is a Runner whose first `debug workers` probe fails the way a busy host's
// does (the probe's deadline expires), and whose later probes answer.
type slowFirstProbe struct{ calls atomic.Int32 }

func (s *slowFirstProbe) Run(context.Context, string, ...string) (string, error) {
	if s.calls.Add(1) == 1 {
		return "", context.DeadlineExceeded
	}
	return "oci.process-mode:SANDBOX", nil
}

// liveDaemonFixture lays out what a running daemon leaves on disk — its record at
// max-parallelism=4, its socket, and its one-instance lock HELD — and swaps startDaemon for
// a recorder, so a test can assert that nothing was started.
func liveDaemonFixture(t *testing.T) (cfg string, record string, started *atomic.Int32) {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	sock, stateRoot, err := EnsureDirs()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	record = DaemonConfig(DaemonOptions{MaxParallelism: 4})
	if err := os.WriteFile(cfg, []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sock, nil, 0o600); err != nil { // the probe stats the socket
		t.Fatal(err)
	}
	// The daemon's own lock, held for the test's life exactly as buildkitd holds it.
	release, err := lock.AcquireFileLock(filepath.Join(stateRoot, LockName), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = release() })
	started = &atomic.Int32{}
	old := startDaemon
	startDaemon = func(context.Context, string, []string) error {
		started.Add(1)
		return nil
	}
	t.Cleanup(func() { startDaemon = old })
	return cfg, record, started
}

func assertRecord(t *testing.T, cfg, want string) {
	t.Helper()
	got, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("the live daemon's record was rewritten:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// A live daemon whose first probe misses its deadline (a busy host), asked for by a caller
// with no opinion (deploykit.EmitVmBox passes DaemonOptions{}): Ensure must wait for the
// daemon and attach, keeping its record and starting nothing.
func TestEnsureSlowProbeOnALiveDaemonKeepsItsRecord(t *testing.T) {
	cfg, record, started := liveDaemonFixture(t)
	d, err := Ensure(context.Background(), &slowFirstProbe{}, DaemonOptions{})
	if err != nil {
		t.Fatalf("Ensure against a live, busy daemon: %v", err)
	}
	if d.Started || started.Load() != 0 {
		t.Errorf("a second daemon was started on a live root (Started=%v, spawns=%d)", d.Started, started.Load())
	}
	assertRecord(t, cfg, record)
	// The case that failed every build on the host: a later caller asking for the daemon's
	// real value must attach, not be told the daemon runs at 0.
	if _, err := Ensure(context.Background(), fakeWorkers{}, DaemonOptions{MaxParallelism: 4}); err != nil {
		t.Fatalf("a build asking for the daemon's real value was refused: %v", err)
	}
}

// A caller whose context is already done proves nothing about the daemon: Ensure returns the
// context error and leaves the live daemon's record alone.
func TestEnsureDoneContextOnALiveDaemonTouchesNothing(t *testing.T) {
	cfg, record, started := liveDaemonFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Ensure(ctx, &slowFirstProbe{}, DaemonOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Ensure with a done context must return it, got %v", err)
	}
	if started.Load() != 0 {
		t.Errorf("a daemon start was attempted for a done context (%d)", started.Load())
	}
	assertRecord(t, cfg, record)
}

// With NO daemon, a done context still writes nothing: the record describes a daemon this
// call starts, and a call that cannot start one must not leave a record behind.
func TestEnsureDoneContextWithNoDaemonWritesNoRecord(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cfg, err := ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Ensure(ctx, fakeWorkers{}, DaemonOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ensure with a done context must return it, got %v", err)
	}
	if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Fatalf("a record was written for a daemon that was never started (stat err=%v)", err)
	}
}

// Concurrent callers on an EMPTY root start exactly ONE daemon. Without the drive's ensure
// lock every caller that probed before the first daemon came up wrote the record and spawned
// its own daemon; the losers die on the daemon lock, and the record is the last writer's.
func TestEnsureConcurrentCallersStartOneDaemon(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var spawns atomic.Int32
	var held []func() error
	var mu sync.Mutex
	old := startDaemon
	startDaemon = func(_ context.Context, _ string, args []string) error {
		spawns.Add(1)
		var root, sock string
		for i, a := range args {
			switch {
			case a == "--root" && i+1 < len(args):
				root = args[i+1]
			case a == "--addr" && i+1 < len(args):
				sock = args[i+1][len("unix://"):]
			}
		}
		// What buildkitd does at start: take its root lock (a second daemon fails), then listen.
		release, err := lock.AcquireFileLock(filepath.Join(root, LockName), false)
		if err != nil {
			return err
		}
		mu.Lock()
		held = append(held, release)
		mu.Unlock()
		return os.WriteFile(sock, nil, 0o600)
	}
	t.Cleanup(func() {
		startDaemon = old
		for _, r := range held {
			_ = r()
		}
	})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := Ensure(context.Background(), fakeWorkers{}, DaemonOptions{MaxParallelism: 4})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("a concurrent Ensure failed: %v", err)
		}
	}
	if n := spawns.Load(); n != 1 {
		t.Fatalf("%d daemons were spawned on one root by concurrent callers, want 1", n)
	}
}

// Regression test for opencharly/sdk#665: a live daemon whose record names a different
// max-parallelism than the caller asks for. The setting is fixed at daemon start and the
// daemon is shared by every session on the host, so a caller that refused it blocked every
// build until someone stopped the daemon by hand. The record here is the one a no-opinion
// caller renders (no max-parallelism key): the shape measured on the host that failed every
// build asking for 4. Ensure must attach, keep the record, start nothing, and REPORT the
// difference on stderr. It FAILS on the tree that returns the mismatch as an error.
func TestEnsureAdoptsALiveDaemonWithADifferentParallelism(t *testing.T) {
	cfg, _, started := liveDaemonFixture(t)
	record := DaemonConfig(DaemonOptions{})
	if err := os.WriteFile(cfg, []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	oldErr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = oldErr })
	d, err := Ensure(context.Background(), fakeWorkers{}, DaemonOptions{MaxParallelism: 4})
	_ = w.Close()
	os.Stderr = oldErr
	if err != nil {
		t.Fatalf("a build asking for max-parallelism=4 was refused by a live daemon recorded at 0: %v", err)
	}
	if d.Started || started.Load() != 0 {
		t.Errorf("a daemon was started on a live root (Started=%v, spawns=%d)", d.Started, started.Load())
	}
	if d.MaxParallelism != 0 {
		t.Errorf("the attached daemon must carry the running daemon's recorded value 0, got %d", d.MaxParallelism)
	}
	assertRecord(t, cfg, record)
	report, _ := io.ReadAll(r)
	for _, want := range []string{"max-parallelism=0", "4 was requested", d.Socket} {
		if !strings.Contains(string(report), want) {
			t.Errorf("the running-daemon report must name %q:\n%s", want, report)
		}
	}
}
