package buildkitdrive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/opencharly/spec/lock"
)

// RootlesskitBinary is the wrapper a rootless daemon must be started through: a bare
// `buildkitd --rootless` refuses to start and names it, and the wrapper is what creates
// the user namespace the daemon's process sandbox needs.
const RootlesskitBinary = "rootlesskit"

// DaemonBinary is the daemon itself, launched as an argument of the wrapper.
const DaemonBinary = "buildkitd"

// ReadinessTimeout bounds how long Ensure waits for a freshly started daemon to answer.
// It is a deadline, not a retry ladder: on expiry Ensure FAILS and says so.
const ReadinessTimeout = 15 * time.Second

// readinessInterval is the gap between readiness probes. The daemon needs to create a
// socket and open its stores, which is tens to hundreds of milliseconds on a warm root and
// seconds on a cold one; the probe is cheap, so the interval is short and the deadline does
// the bounding.
const readinessInterval = 100 * time.Millisecond

// Daemon is a rootless BuildKit daemon the drive can talk to.
type Daemon struct {
	// Socket is the unix socket address (a path, not a URL).
	Socket string
	// StateRoot is the daemon's persistent --root.
	StateRoot string
	// Config is the rendered daemon config path.
	Config string
	// Started is true when THIS Ensure started the daemon, false when it attached to one
	// already listening. The distinction matters to the caller: a daemon it started is one
	// it may leave running (the persistent root makes a later start cheap) but did not
	// inherit.
	Started bool
	// MaxParallelism is the daemon's max-parallelism: the value the drive started it with,
	// or, for a daemon it attached to, the value that daemon's record names.
	MaxParallelism int
	// WorkerLabels is the daemon's own report of its workers, as returned by Workers. It is
	// the evidence that the rendered config took effect (`oci.process-mode:SANDBOX` for the
	// OCI worker), and it is recorded here rather than fetched by a dangling accessor,
	// because the readiness probe already asks exactly this question.
	WorkerLabels string
}

// Addr is the socket as a buildctl address.
func (d *Daemon) Addr() string { return "unix://" + d.Socket }

// Ensure returns a daemon listening on the resolver's socket, starting one if none is.
//
// The shape is measured, not invented: a rootless daemon is started as
//
//	rootlesskit --state-dir=<state> --net=host buildkitd --rootless \
//	    --root <state root> --addr unix://<socket> --config <buildkitd.toml>
//
// and needs NO added capability (the measured worker reports `oci.process-mode:SANDBOX`
// with CapEff 0), so no `--oci-worker-no-process-sandbox` and no privilege escalation is
// involved. The wrapper does not daemonize — it stays in the foreground of the process the
// drive starts — which is why Ensure releases the child rather than waiting on it: the
// daemon must outlive the call for the builds that follow.
func Ensure(ctx context.Context, r Runner, opts DaemonOptions) (*Daemon, error) {
	if r == nil {
		return nil, fmt.Errorf("buildkitdrive: Ensure: no runner")
	}
	sock, stateRoot, err := EnsureDirs()
	if err != nil {
		return nil, err
	}
	return ensure(ctx, r, sock, stateRoot, opts, func(ctx context.Context, logPath string, args []string) error {
		return startDaemon(ctx, logPath, args)
	})
}

// ensure is Ensure for a daemon on this socket and state root, which start starts.
func ensure(ctx context.Context, r Runner, sock, stateRoot string, opts DaemonOptions, start func(context.Context, string, []string) error) (*Daemon, error) {
	cfg := filepath.Join(stateRoot, ConfigName)
	d := &Daemon{Socket: sock, StateRoot: stateRoot, Config: cfg, MaxParallelism: opts.MaxParallelism}
	// ⚑ ONE decision at a time per state root. Without this, two callers that both see no
	// daemon both write the record and both start one; the loser dies on the daemon's own
	// lock, and the record is whichever caller wrote LAST — not the daemon's.
	release, err := lock.AcquireFileLock(filepath.Join(stateRoot, EnsureLockName), true)
	if err != nil {
		return nil, fmt.Errorf("buildkitdrive: ensure lock: %w", err)
	}
	defer func() { _ = release() }()
	if d.ready(ctx, r) {
		return d.attach(opts)
	}
	// ⚑ A failed probe is NOT proof that no daemon runs. It also fails when the caller's
	// context is done and when a busy host makes `buildctl` miss the probe deadline — and
	// acting on either as "no daemon" REWROTE a live daemon's record (opencharly/sdk#684:
	// measured, a record without max-parallelism under a daemon running at 4, so the record
	// no longer describes the daemon it sits beside). So a
	// done context ends the call without touching anything, and liveness is decided by the
	// daemon's own one-instance lock on the state root, which it holds for its whole life
	// regardless of how fast it answers.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	owned, err := daemonOwnsRoot(stateRoot)
	if err != nil {
		return nil, err
	}
	if owned {
		// A live daemon that did not answer in time: wait for it, never rewrite its record
		// and never start a second one on its root.
		if err := d.waitReady(ctx, r); err != nil {
			return nil, err
		}
		return d.attach(opts)
	}
	// No daemon owns the root. The drive always has an opinion now (the GC budget is a
	// package default), so it writes the full rendered config when it differs; the file
	// then describes the daemon this call is about to start.
	if err := writeIfChanged(cfg, DaemonConfig(opts)); err != nil {
		return nil, err
	}
	args := DaemonArgs(sock, stateRoot, cfg)
	// ⚑ The daemon OUTLIVES the caller, so it must NOT inherit the caller's streams. A
	// detached child holding the parent's stderr keeps the parent's I/O open, and a
	// short-lived caller then cannot finish: measured as a package-level gate failure —
	// "Test I/O incomplete 1m0s after exiting / exec: WaitDelay expired before I/O
	// complete" — even though every assertion in the test had PASSED. Its output belongs
	// in a log beside its state root, which is also where a reader looks for the daemon's
	// own startup diagnostics.
	logPath := filepath.Join(stateRoot, LogName)
	if err := start(ctx, logPath, args); err != nil {
		return nil, err
	}
	d.Started = true
	if err := d.waitReady(ctx, r); err != nil {
		return nil, err
	}
	return d, nil
}

// attach accepts a daemon that is already listening. Its settings are FIXED for its
// lifetime: the config file is read back and compared, and a differing value is reported as
// a named mismatch rather than silently ignored, force-applied or refused.
//
// ⚑ WHY NO RESTART, measured rather than preferred: the daemon is a detached `rootlesskit`
// tree that RE-EXECS itself, so there is no single pid to record, probe or signal — a
// liveness probe on the recorded parent reports a LIVE daemon as dead (observed), and every
// restart variant tried here failed on that identity problem in one form or another (a stale
// rootlesskit state-dir lock, a socket file left behind by a killed daemon, an unowned daemon
// answering for the one we thought we replaced). Applying a changed daemon-level setting
// reliably therefore needs a SUPERVISOR (a user unit), which is a design decision this
// package does not take on its own.
func (d *Daemon) attach(opts DaemonOptions) (*Daemon, error) {
	// max-parallelism and the GC policy are daemon-start settings. A mismatch is reported,
	// not fatal: both are performance contracts, and failing every build on a host whose
	// shared daemon was started with another value is worse than a build at that value. An
	// unreadable record reads as the daemon's own default for max-parallelism (0, unbounded)
	// and says nothing about GC.
	raw, rerr := os.ReadFile(d.Config)
	d.MaxParallelism = ConfigMaxParallelism(string(raw))
	reports := []func(string, DaemonOptions) (string, bool){ParallelismMismatch}
	if rerr == nil {
		reports = append(reports, GCConfigMismatch)
	}
	for _, report := range reports {
		if msg, mismatch := report(string(raw), opts); mismatch {
			fmt.Fprintf(os.Stderr, "%s (socket %s)\n", strings.TrimRight(msg, "\n"), d.Socket)
		}
	}
	return d, nil
}

// waitReady polls the daemon until it answers, the deadline passes, or the caller gives up.
// It is a deadline, not a retry ladder: on expiry it FAILS and says why.
func (d *Daemon) waitReady(ctx context.Context, r Runner) error {
	logPath := filepath.Join(d.StateRoot, LogName)
	deadline := time.Now().Add(ReadinessTimeout)
	for {
		if d.ready(ctx, r) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("buildkitdrive: the daemon did not answer on %s within %s (state root %s); %s", d.Socket, ReadinessTimeout, d.StateRoot, logTail(logPath, 6))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(readinessInterval):
		}
	}
}

// daemonOwnsRoot reports whether a daemon holds the state root's one-instance lock. BuildKit
// takes it at start and keeps it for its whole life, so it answers "is a daemon running here"
// even while the daemon is too busy to answer a probe — measured: HELD while the daemon runs,
// free once it stops. The probe takes the lock only non-blockingly and releases it at once.
func daemonOwnsRoot(stateRoot string) (bool, error) {
	release, err := lock.AcquireFileLock(filepath.Join(stateRoot, LockName), false)
	if errors.Is(err, lock.ErrLockBusy) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("buildkitdrive: probing the daemon lock: %w", err)
	}
	return false, release()
}

// daemonEnvAllow names the caller variables the daemon may inherit.
//
// The daemon OUTLIVES the process that starts it and is shared by every caller on the
// host (the state root is per-user), so it must not carry the starting job's identity. A
// GitHub Actions runner sets RUNNER_TRACKING_ID on every process a job starts and, at job
// end, SIGKILLs every process that still carries it (runner v2.337.0,
// src/Runner.Worker/JobExtension.cs — "Terminate orphan process"), so an inherited value
// makes the shared daemon a casualty of the job that happens to start it. Everything else
// stays behind.
var daemonEnvAllow = map[string]bool{
	"HOME":   true,
	"PATH":   true,
	"TMPDIR": true,
	// USER is load-bearing, not decoration: buildkitd decides it runs rootless by reading
	// $USER (v0.34.1, cmd/buildkitd/main.go:640-650, isRootlessConfig). Without it the
	// daemon takes the ROOTFUL trace socket /run/buildkit/otel-grpc.sock, which a non-root
	// daemon cannot bind (`failed to create unix socket on /run/buildkit/otel-grpc.sock:
	// permission denied`), so the daemon never serves.
	"USER": true,
}

// daemonEnv returns the environment the daemon child is started with: the allowlisted
// variables from environ, plus every XDG_* base (rootlesskit and the daemon resolve their
// runtime paths from those). It DERIVES BY ALLOWLIST rather than dropping a known key,
// because a denylist has to name the next CI runner's spelling of job identity; it is
// PURE, so a unit test asserts the scrub without launching a daemon.
func daemonEnv(environ []string) []string {
	out := make([]string, 0, len(daemonEnvAllow)+5)
	for _, kv := range environ {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if daemonEnvAllow[key] || strings.HasPrefix(key, "XDG_") {
			out = append(out, kv)
		}
	}
	return out
}

// startDaemon launches the detached rootlesskit/daemon process and releases it.
//
// It is a package variable, not an inline exec, so Ensure's decision to WRITE the rendered
// config before it starts a daemon is exercised by a unit test without launching a real
// daemon (a unit test that needed rootlesskit, a user namespace and a socket would be a bed,
// not a gate). The production value is the measured one.
var startDaemon = func(ctx context.Context, logPath string, args []string) error {
	return launch(ctx, RootlesskitBinary, daemonEnv(os.Environ()), logPath, args)
}

// launch starts a daemon that outlives the call, with this environment.
func launch(ctx context.Context, binary string, env []string, logPath string, args []string) error {
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("buildkitdrive: daemon log %s: %w", logPath, err)
	}
	defer func() { _ = logFile.Close() }() // the child keeps its own descriptor
	cmd := exec.CommandContext(ctx, binary, args...)
	// The daemon outlives its caller, so it must not inherit the caller's identity:
	// a CI runner kills every process that still carries the job's RUNNER_TRACKING_ID
	// at job end.
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("buildkitdrive: start %s: %w", binary, err)
	}
	// Release rather than Wait: the daemon outlives this call by design, and releasing
	// hands its reaping to init instead of leaving a zombie behind.
	if err := cmd.Process.Release(); err != nil {
		return fmt.Errorf("buildkitdrive: release %s: %w", RootlesskitBinary, err)
	}
	return nil
}

// DaemonArgs renders the daemon's spawn argv.
//
// It is a PURE function on purpose: the address it carries must be the SOCKET PATH, and a
// unit test can assert that without a daemon, an engine or a user namespace. The measured
// shape is `rootlesskit --state-dir=<state> --net=host buildkitd --rootless --root <root>
// --addr unix://<socket> --config <toml>`, which needs no added capability
// (`oci.process-mode:SANDBOX`, CapEff 0) and no `--oci-worker-no-process-sandbox`.
func DaemonArgs(socketPath, stateRoot, configPath string) []string {
	return []string{
		"--state-dir=" + filepath.Join(filepath.Dir(socketPath), "rootlesskit-state"),
		"--net=host",
		DaemonBinary, "--rootless",
		"--root", stateRoot,
		"--addr", "unix://" + socketPath,
		"--config", configPath,
	}
}

// logTail returns the last n lines of the daemon log, so a start failure carries its REASON
// rather than only the fact that nothing answered.
func logTail(path string, n int) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("daemon log %s: %v", path, err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 1 && lines[0] == "" {
		return fmt.Sprintf("daemon log %s: (empty)", path)
	}
	return "daemon log: " + strings.Join(lines, " | ")
}

// ready reports whether a daemon answers on the socket, and records what it reports.
//
// It asks through Workers so the kit has exactly ONE place that knows how to interrogate a
// daemon about its workers; the answer lands on the Daemon as evidence rather than being
// discarded.
func (d *Daemon) ready(ctx context.Context, r Runner) bool {
	if _, err := os.Stat(d.Socket); err != nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, readinessInterval*5)
	defer cancel()
	out, err := Workers(probeCtx, r, d)
	if err != nil {
		return false
	}
	d.WorkerLabels = out
	return true
}

// writeIfChanged writes content to path only when it differs, so an ensure that changes
// nothing does not touch the daemon's config mtime.
func writeIfChanged(path, content string) error {
	if cur, err := os.ReadFile(path); err == nil && string(cur) == content {
		return nil
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("buildkitdrive: write %s: %w", path, err)
	}
	return nil
}

// Workers returns the daemon's worker labels, which is the evidence that a worker is
// configured the way this drive expects (`oci.process-mode:SANDBOX` for the OCI worker).
func Workers(ctx context.Context, r Runner, d *Daemon) (string, error) {
	out, err := r.Run(ctx, BuildctlBinary, "--addr", d.Addr(), "debug", "workers")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
