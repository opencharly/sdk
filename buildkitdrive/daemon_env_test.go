package buildkitdrive

import (
	"slices"
	"strings"
	"testing"
)

// TestDaemonEnvDropsJobIdentityAndKeepsRuntimeRoots is the control for
// opencharly/sdk#778. The daemon OUTLIVES the process that starts it and is shared by
// every caller on the host, so the environment it is spawned with must not carry the
// starting job's identity: a GitHub Actions runner sets RUNNER_TRACKING_ID on every
// process a job starts and, at job end, SIGKILLs every process that still carries it
// (runner v2.337.0, src/Runner.Worker/JobExtension.cs). Measured on the CI fleet: it
// killed the shared buildkitd mid-build and a concurrent build died with
// `Unavailable: error reading from server: EOF`. daemonEnv is the allowlist that keeps
// the daemon; it must keep HOME/PATH/TMPDIR/USER and the XDG roots, and drop everything
// else.
func TestDaemonEnvDropsJobIdentityAndKeepsRuntimeRoots(t *testing.T) {
	environ := []string{
		"HOME=/home/ubuntu",
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"TMPDIR=/var/tmp",
		"USER=ubuntu",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"XDG_CACHE_HOME=/home/ubuntu/.cache",
		"XDG_STATE_HOME=/home/ubuntu/.local/state",
		"RUNNER_TRACKING_ID=0f7c5d1e-6a2b-4c3d-8e9f-1a2b3c4d5e6f",
		"RUNNER_NAME=charly-ci-no-2",
		"RUNNER_OS=Linux",
		"GITHUB_ACTIONS=true",
		"GITHUB_RUN_ID=47970015800",
		"ACTIONS_RUNTIME_TOKEN=an-actions-secret",
		"ACTIONS_CACHE_URL=https://example.invalid/",
		"UNRELATED=value",
	}

	// The fixture must really carry the identity the scrub removes: without this, a
	// tree that leaks every variable would pass an "equals" check against a fixture
	// that never contained them.
	for _, marker := range []string{"RUNNER_TRACKING_ID=", "RUNNER_NAME=", "GITHUB_ACTIONS=", "ACTIONS_RUNTIME_TOKEN="} {
		if !slices.ContainsFunc(environ, func(kv string) bool { return strings.HasPrefix(kv, marker) }) {
			t.Fatalf("the fixture is broken: %q is not in the input", marker)
		}
	}

	got := daemonEnv(environ)
	want := []string{
		"HOME=/home/ubuntu",
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"TMPDIR=/var/tmp",
		"USER=ubuntu",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"XDG_CACHE_HOME=/home/ubuntu/.cache",
		"XDG_STATE_HOME=/home/ubuntu/.local/state",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("daemonEnv() =\n%q\nwant only the allowlisted runtime roots\n%q", got, want)
	}
	// USER is not optional: buildkitd's isRootlessConfig() reads it to choose the rootless
	// trace socket; without it the daemon binds the rootful path and fails to start.
	if !slices.Contains(got, "USER=ubuntu") {
		t.Fatal("daemonEnv dropped USER; buildkitd cannot detect rootless mode without it")
	}
	for _, kv := range got {
		key, _, _ := strings.Cut(kv, "=")
		for _, prefix := range []string{"RUNNER_", "GITHUB_", "ACTIONS_"} {
			if strings.HasPrefix(key, prefix) {
				t.Errorf("daemonEnv kept the CI job-identity variable %q", key)
			}
		}
	}
}
