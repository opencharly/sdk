package deploykit

// vm_box_emit_e2e_test.go — LIVE end-to-end proof of the flatten path: it calls
// EmitVmBoxAt on a REAL COW overlay with the REAL container engine, then extracts
// the disk the emitted box carries and asserts (a) it is NOT zero-length (i.e. the
// flatten target did NOT collide with / truncate the source) and (b) it carries no
// backing file (self-contained). Skips cleanly when podman/qemu-img are absent.

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkitdrive"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

func TestEmitVmBoxAt_OverlayIsFlattenedIntoSelfContainedBox(t *testing.T) {
	isolateDaemonRoots(t)
	if _, err := exec.LookPath("qemu-img"); err != nil {
		t.Skip("qemu-img not installed — live tool required")
	}
	requireUsableEngine(t)
	requireBuildkitDrive(t)
	dir := t.TempDir()

	base := filepath.Join(dir, "base.qcow2")
	overlay := filepath.Join(dir, "disk.qcow2")
	if out, err := exec.Command("qemu-img", "create", "-f", "qcow2", base, "32M").CombinedOutput(); err != nil {
		t.Fatalf("create base: %v: %s", err, out)
	}
	if out, err := exec.Command("qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", base, overlay, "32M").CombinedOutput(); err != nil {
		t.Fatalf("create overlay: %v: %s", err, out)
	}
	// The overlay MUST carry a backing file — otherwise the test proves nothing.
	if v, err := isQcow2Overlay(overlay); err != nil || !v {
		t.Fatalf("precondition: isQcow2Overlay(overlay)=(%v,%v), want (true,nil)", v, err)
	}

	ref := "localhost/oc-vmboxe2e:" + strings.ToLower(rand.Text())
	defer exec.Command("podman", "rmi", "-f", ref).Run() //nolint:errcheck

	if err := EmitVmBoxAt(context.Background(), "podman", ref, &spec.VmBoxMetadata{Description: "e2e"}, overlay, VmBoxDiskPath); err != nil {
		t.Fatalf("EmitVmBoxAt: %v", err)
	}

	cid := createContainer(t, ref)
	defer exec.Command("podman", "rm", "-f", cid).Run() //nolint:errcheck

	extracted := filepath.Join(dir, "extracted.qcow2")
	if out, err := exec.Command("podman", "cp", cid+":"+VmBoxDiskPath, extracted).CombinedOutput(); err != nil {
		t.Fatalf("podman cp: %v: %s", err, out)
	}
	fi, err := os.Stat(extracted)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() == 0 {
		t.Fatalf("emitted disk is ZERO-LENGTH — the flatten target collided with/truncated the source")
	}
	info, err := exec.Command("qemu-img", "info", extracted).CombinedOutput()
	if err != nil {
		t.Fatalf("qemu-img info on emitted disk: %v: %s", err, info)
	}
	if strings.Contains(string(info), "backing file:") {
		t.Fatalf("emitted disk still has a backing file — not self-contained:\n%s", info)
	}
	t.Logf("emitted disk: %d bytes, self-contained\n%s", fi.Size(), info)
}

// TestEmitVmBox_RemovesTheExportWhenTheBridgeFails is the FAILURE-path proof for the export's
// lifecycle: the build succeeds, the bridge cannot (an engine name no capability table knows),
// and the staged archive must STILL be gone. Without the deferred cleanup the archive survives
// the failure — which is exactly how a failed build leaked a multi-GB tarball
// (opencharly/plugin-build#64, 68 GiB of them on one host).
func TestEmitVmBox_RemovesTheExportWhenTheBridgeFails(t *testing.T) {
	isolateDaemonRoots(t)
	requireBuildkitDrive(t)
	dir := t.TempDir()
	disk := filepath.Join(dir, "disk.raw")
	if err := os.WriteFile(disk, make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	ref := "probe/vm-export-cleanup:test"
	meta := &spec.VmBoxMetadata{Description: "export cleanup probe"}

	// Fail the BRIDGE deterministically: point the engine binary at a path that does not
	// exist, so the build succeeds and the load cannot.
	prev := kit.EngineBinary
	kit.EngineBinary = func(string) string { return filepath.Join(dir, "no-such-engine") }
	defer func() { kit.EngineBinary = prev }()

	if err := EmitVmBoxAt(context.Background(), "podman", ref, meta, disk, "/disk.raw"); err == nil {
		t.Fatal("a missing engine binary must fail the bridge")
	}

	stage, err := buildkitdrive.StageDir()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "vm-export-cleanup") {
			t.Fatalf("the export archive %s survived a failed bridge", e.Name())
		}
	}
}

// TestEmitVmBoxAt_StagesUnderTheCacheRootNotTMPDIR proves the build context is staged in the
// cache root's staging directory, not in $TMPDIR: it exists after the emit (only the staging
// path creates it), it is empty (the emit removed its tree), and $TMPDIR holds no emit tree.
func TestEmitVmBoxAt_StagesUnderTheCacheRootNotTMPDIR(t *testing.T) {
	isolateDaemonRoots(t)
	if _, err := exec.LookPath("qemu-img"); err != nil {
		t.Skip("qemu-img not installed — live tool required")
	}
	requireUsableEngine(t)
	requireBuildkitDrive(t)
	dir := t.TempDir()
	disk := filepath.Join(dir, "disk.qcow2")
	if out, err := exec.Command("qemu-img", "create", "-f", "qcow2", disk, "32M").CombinedOutput(); err != nil {
		t.Fatalf("create disk: %v: %s", err, out)
	}
	cache := t.TempDir()
	t.Setenv("CHARLY_CACHE_HOME", cache)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	ref := "localhost/oc-vmboxstaging:" + strings.ToLower(rand.Text())
	defer exec.Command("podman", "rmi", "-f", ref).Run() //nolint:errcheck
	if err := EmitVmBoxAt(context.Background(), "podman", ref, &spec.VmBoxMetadata{Description: "staging"}, disk, VmBoxDiskPath); err != nil {
		t.Fatalf("EmitVmBoxAt: %v", err)
	}
	left, err := os.ReadDir(filepath.Join(cache, "staging"))
	if err != nil {
		t.Fatalf("the staging directory was not used: %v", err)
	}
	if len(left) != 0 {
		t.Fatalf("the staging directory holds %d leftover entries after the emit", len(left))
	}
	if m, _ := filepath.Glob(filepath.Join(tmp, "vm-box-emit-*")); len(m) != 0 {
		t.Fatalf("the emit staged in TMPDIR: %v", m)
	}
}
