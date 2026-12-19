package kit

// images.go — generic container-image teardown helper for co-located deploy plugins (a plugin runs ON
// the host, so it can drive the host container engine directly). The externalized pod deploy plugin
// drops its synthesized overlay images itself here, instead of forwarding to a hidden core command.

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/proc"
)

// runEngineCommand runs an engine command bounded by ctx under the D-PROTO-8 stop sequence
// (proc.Bind): at the bound the command's process group is asked to stop, gets the grace, and is
// ended, and the output drain is bounded by the same grace, so a descendant holding the output
// pipe cannot keep the call past its bound plus its grace.
//
// The bound is also where the kill can be DIAGNOSED: a local engine command has a pid, so when
// the bound fires the message names what was absent — the process was still alive and had
// produced no output, or it was already gone — instead of reporting only that a bound fired (see
// stepkit/never_hang_evidence.go). Liveness is read in OnStop, which runs when the bound fires and before
// the first signal, so the datum is about the command and not about the stop sequence.
func runEngineCommand(ctx context.Context, engineBin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, engineBin, args...)
	start := time.Now()
	var killedPid int
	var killedAlive bool
	stop := proc.Bind(cmd, proc.CallGrace)
	stop.OnStop(func(pid int) {
		killedPid = pid
		killedAlive = syscall.Kill(pid, 0) == nil
	})
	out, err := stop.Output()
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		ev := stepkit.ObserveLocalKill(killedPid, start, time.Now(), func(int) bool { return killedAlive })
		if dl, ok := ctx.Deadline(); ok {
			ev.Bound = dl.Sub(start)
		}
		return string(out), fmt.Errorf("%s", stepkit.AnnotateNeverHangKillWithEvidence(err.Error(), ev))
	}
	return string(out), err
}

// engineCommandTimeout bounds every engine command RemoveImagesByReference runs.
// Under heavy concurrent load the container engine can stall (a saturated podman
// daemon), and an unbounded exec would hang the calling bed's cleanup step in
// futex_wait forever (the recurring deploy-del/remove stall). A package var (not a
// const) so a test can shorten it. On expiry the command runs the stop sequence (runEngineCommand).
var engineCommandTimeout = 2 * time.Minute

// RemoveImagesByReference best-effort removes every local image whose repository BASENAME exactly
// equals `reference` (e.g. "<deploy>-overlay") via `<engineBin> images … | rmi`. Silent on error
// (image cleanup is best-effort). engineBin is the resolved engine binary (the host resolves
// "podman"/"docker"/"auto" and passes the concrete binary — kit does no detection).
//
// The `--filter reference=<reference>` glob is NOT trusted alone: podman lists EVERY repo:tag of any
// matched image ID, so a base image or a cross-deploy image that shares content (same image ID as the
// overlay) leaks into the output. rmi'ing those blindly would destroy the base + unrelated deploys'
// images. So the emitted repo is re-checked in Go and only the EXACT `<reference>` repo is deleted.
func RemoveImagesByReference(engineBin, reference string) {
	if engineBin == "" {
		engineBin = "podman"
	}
	// Bound the engine commands with a timeout: under heavy concurrent load the
	// container engine can stall (a saturated podman daemon), and an unbounded
	// exec would hang the calling bed's cleanup step in futex_wait forever (the
	// recurring deploy-del/remove stall). Fail fast instead — image cleanup is
	// best-effort, so a timed-out list/rmi is a skipped cleanup, never a hang.
	ctx, cancel := context.WithTimeout(context.Background(), engineCommandTimeout)
	defer cancel()
	out, err := runEngineCommand(ctx, engineBin, "images",
		"--filter", "reference="+reference, "--format", "{{.Repository}} {{.Tag}}")
	if err != nil {
		return
	}
	for _, ref := range exactRepoRefs(out, reference) {
		_, _ = runEngineCommand(ctx, engineBin, "rmi", ref)
	}
}

// exactRepoRefs parses `<repository> <tag>` lines and returns the "<repository>:<tag>" refs whose
// repository BASENAME (the last path segment) exactly equals reference. This filters out the base and
// cross-deploy images that podman's reference filter leaks via shared image IDs, so only the deploy's
// own `<reference>` overlay is dropped. Split out as a pure function so the (destructive) selection is
// unit-testable without a live engine.
func exactRepoRefs(imagesOutput, reference string) []string {
	var refs []string
	for _, line := range strings.Split(strings.TrimSpace(imagesOutput), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		repo, tag := fields[0], fields[1]
		base := repo
		if i := strings.LastIndex(repo, "/"); i >= 0 {
			base = repo[i+1:]
		}
		if base == reference {
			refs = append(refs, repo+":"+tag)
		}
	}
	return refs
}
