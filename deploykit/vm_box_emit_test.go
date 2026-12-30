package deploykit

// vm_box_emit_test.go — the VM-box metadata contract tests: the label wire round-trip and
// the struct ↔ label completeness gate (the sdk build breaks when a VmBoxMetadata field is
// added without a VmBoxLabelMap entry).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestVmBoxMetadataLabelRoundTrip proves the whole VmBoxMetadata struct round-trips
// through its single JSON OCI label (ai.opencharly.vm.box): marshal → unmarshal is an
// identity — this test pins that the Go wire form survives the trip (sdk-side mirror of
// spec's TestVmBoxMetadataLabelRoundTrip, pinned through the sdk's go.mod spec require).
func TestVmBoxMetadataLabelRoundTrip(t *testing.T) {
	in := spec.VmBoxMetadata{
		Distro:        "fedora",
		Arch:          "x86_64",
		BaseUser:      "fedora",
		SSHUser:       "charly",
		Firmware:      "uefi-secure",
		Init:          "systemd",
		CharlyInstall: "scp",
		Version:       "0.2026245.0",
		Source: spec.VmBoxSource{
			Kind:         "clone",
			FromVm:       "base-vm",
			FromSnapshot: "snap-1",
		},
		Description: "fedora 43 layered base VM",
		Step: []spec.Step{
			{Run: "true"},
		},
	}

	wire, err := json.Marshal(&in)
	if err != nil {
		t.Fatalf("marshal VmBoxMetadata: %v", err)
	}

	var out spec.VmBoxMetadata
	if err := json.Unmarshal(wire, &out); err != nil {
		t.Fatalf("unmarshal VmBoxMetadata: %v\nwire: %s", err, wire)
	}

	if !reflect.DeepEqual(in, out) {
		t.Errorf("VmBoxMetadata did not round-trip through JSON:\n in: %+v\nout: %+v", in, out)
	}
}

// TestVmBoxLabelCompleteness — every exported field on spec.VmBoxMetadata must have a
// VmBoxLabelMap entry (the struct ↔ label sync table in spec). Adding a field without
// a mapping breaks the build here, enforcing the invariant "every VM-box metadata field
// rides the ai.opencharly.vm.box label".
func TestVmBoxLabelCompleteness(t *testing.T) {
	if err := spec.CheckVmBoxLabelCompleteness(); err != nil {
		t.Fatal(err)
	}
}

// isolateDaemonRoots points every daemon root this package's tests can resolve at the
// test's own temp dirs, so `go test ./...` never starts, adopts or reclaims the host's
// SHARED per-user daemon. That daemon belongs to whichever process started it, and a CI
// runner kills every process still carrying the owning job's RUNNER_TRACKING_ID at job
// end, so a test that adopted it would be killed with that job. The CHARLY_* overrides
// are cleared with it: each names a COMPLETE charly root, so a host that sets one would
// otherwise defeat the XDG values.
func isolateDaemonRoots(t *testing.T) {
	t.Helper()
	cacheDir, stateDir := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("XDG_STATE_HOME", stateDir)
	// A UNIX socket address is capped at 108 bytes (sun_path), and rootlesskit binds
	// <runtime>/charly/rootlesskit-state/api.sock under the runtime root. A t.TempDir()
	// path carries the test's name and overflows that cap — the bind fails with
	// `invalid argument` — so the runtime root is a SHORT temp dir, falling back to /tmp
	// when TMPDIR itself is long.
	const sunPathMax = 108
	const rootlesskitSockTail = "/charly/rootlesskit-state/api.sock"
	base := os.TempDir()
	if len(base)+len("/sdkrt-XXXXXXXXXX")+len(rootlesskitSockTail)+1 > sunPathMax {
		base = "/tmp"
	}
	runtimeDir, err := os.MkdirTemp(base, "sdkrt-")
	if err != nil {
		t.Fatalf("creating the isolated runtime root: %v", err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	for _, key := range []string{"CHARLY_CACHE_HOME", "CHARLY_CACHE_DIR", "CHARLY_STATE_HOME", "CHARLY_RUNTIME_DIR"} {
		t.Setenv(key, "")
	}
	// The daemon is deliberately detached from its starter (buildkitdrive.Release) and
	// carries no job identity a runner would reap it by, so the test that starts a
	// private-root daemon is the one that reaps it.
	t.Cleanup(func() {
		stopIsolatedDaemons(t, cacheDir, runtimeDir)
	})
}

// stopIsolatedDaemons kills every process whose command line names one of the given
// isolated roots. It only ever touches a daemon this test created on its own temp roots;
// the shared production daemon is never named by those paths.
func stopIsolatedDaemons(t *testing.T, markers ...string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		return
	}
	entries, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		return
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(entry)
		if err != nil {
			continue
		}
		if !containsAny(string(raw), markers) {
			continue
		}
		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(entry)))
		if err != nil {
			continue
		}
		if proc, err := os.FindProcess(pid); err == nil {
			_ = proc.Kill()
		}
	}
}

func containsAny(haystack string, needles []string) bool {
	for _, needle := range needles {
		if needle != "" && strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}
