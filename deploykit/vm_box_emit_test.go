package deploykit

// vm_box_emit_test.go — the VM-box metadata contract tests for the sdk half of the
// VM-box cutover (plan task 2). Two pure contract tests (the label wire round-trip +
// the struct ↔ label completeness gate — the sdk build breaks when a VmBoxMetadata
// field is added without a VmBoxLabelMap entry) and one live integration test that
// EMITS a VM box image (EmitVmBox: scratch image + disk layer + metadata labels),
// reads it back (VmCapabilitiesFromLabels), and asserts equality — proving the disk
// COPY is the layer and the labels are the contract end to end on local podman
// storage. The integration test skips when podman is unavailable (t.Skip).

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/spec"
)

// TestVmBoxMetadataLabelRoundTrip proves the whole VmBoxMetadata struct round-trips
// through its single JSON OCI label (ai.opencharly.vm.box): marshal → unmarshal is an
// identity. EmitVmBox writes exactly this JSON as the label value and
// VmCapabilitiesFromLabels reads the struct back from it — this test pins that the Go
// wire form survives the trip (sdk-side mirror of spec's TestVmBoxMetadataLabelRoundTrip,
// pinned through the sdk's go.mod spec require).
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
		Plan: []spec.Step{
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
// rides the ai.opencharly.vm.box label" so VmCapabilitiesFromLabels can reconstruct the
// full contract from a pushed box image.
func TestVmBoxLabelCompleteness(t *testing.T) {
	if err := spec.CheckVmBoxLabelCompleteness(); err != nil {
		t.Fatal(err)
	}
}

// isolateDaemonRoots points every daemon root this package's tests can resolve at the
// test's own temp dirs, so `go test ./...` never starts, adopts or reclaims the host's
// SHARED per-user daemon. That daemon belongs to whichever process started it, and on
// the CI fleet the runner kills every process still carrying the owning job's
// RUNNER_TRACKING_ID at job end (opencharly/sdk#778). The CHARLY_* overrides are cleared
// with it: each names a COMPLETE charly root, so a host that sets one would otherwise
// defeat the XDG values.
func isolateDaemonRoots(t *testing.T) {
	t.Helper()
	cacheDir, stateDir := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("XDG_STATE_HOME", stateDir)
	// A UNIX socket address is capped at 108 bytes (sun_path), and rootlesskit binds
	// <runtime>/charly/rootlesskit-state/api.sock under the runtime root. A t.TempDir()
	// path carries the test's name and overflows that cap — measured as
	// `listen unix .../api.sock: bind: invalid argument` — so the runtime root is a SHORT
	// temp dir, falling back to /tmp when TMPDIR itself is long.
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
	// The daemon is DELIBERATELY detached from its starter (buildkitdrive.Release), so
	// nothing else reaps it. On the shared root the CI runner used to, by killing every
	// process carrying the job's RUNNER_TRACKING_ID — the very behaviour this change
	// removes — so a private-root daemon must be reaped by the test that started it.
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

// TestVmBoxEmitReadBackRoundTrip is the live integration test: EmitVmBox a tiny
// fixture "disk" (a 1-byte file) with a populated metadata contract into local podman
// storage, read the contract back with VmCapabilitiesFromLabels, and assert equality.
// Skips when the engine is absent OR installed-but-unusable (see engineUsable).
func TestVmBoxEmitReadBackRoundTrip(t *testing.T) {
	isolateDaemonRoots(t)
	requireUsableEngine(t)
	requireBuildkitDrive(t)

	diskPath := filepath.Join(t.TempDir(), "disk.qcow2")
	if err := os.WriteFile(diskPath, []byte{0x01}, 0o644); err != nil {
		t.Fatalf("writing fixture disk: %v", err)
	}

	meta := &spec.VmBoxMetadata{
		Distro:        "fedora",
		Arch:          "x86_64",
		BaseUser:      "fedora",
		SSHUser:       "charly",
		Firmware:      "uefi-secure",
		Init:          "systemd",
		CharlyInstall: "scp",
		Version:       "0.2026246.0",
		Source: spec.VmBoxSource{
			Kind: "bootc",
			Box:  "ghcr.io/opencharly/fedora:43",
		},
		Description: "fedora 43 VM box emitted by the sdk",
		Plan: []spec.Step{
			{Run: "true"},
		},
	}

	// Unique ref per run: the label inspect is cache-backed (TTL), so a fresh name
	// guarantees the read hits the image this test just built.
	ref := "localhost/vm-box-emit-test:" + strconv.FormatInt(time.Now().UnixNano(), 10)
	t.Cleanup(func() {
		_ = exec.Command("podman", "rmi", "-f", ref).Run()
	})

	if err := EmitVmBox(context.Background(), "podman", ref, meta, diskPath); err != nil {
		t.Fatalf("EmitVmBox: %v", err)
	}

	got, err := VmCapabilitiesFromLabels("podman", ref)
	if err != nil {
		t.Fatalf("VmCapabilitiesFromLabels: %v", err)
	}
	if got == nil {
		t.Fatal("VmCapabilitiesFromLabels returned nil metadata")
	}
	if !reflect.DeepEqual(got, meta) {
		t.Errorf("VM box metadata did not round-trip through the emitted image:\n in: %+v\nout: %+v", meta, got)
	}

	// The disk COPY must be the image's single layer — the layer is the artifact.
	out, err := exec.Command("podman", "image", "inspect", "--format", "{{len .RootFS.Layers}}", ref).Output()
	if err != nil {
		t.Fatalf("inspecting layer count of %s: %v", ref, err)
	}
	if got := string(out); got != "1\n" {
		t.Errorf("emitted VM box image has %q layers, want 1 (the disk COPY)", got)
	}
}

// TestEmitVmBoxAtContainerDiskPathLive is the LIVE proof of the NEW path: EmitVmBoxAt
// with ContainerDiskPath emits a real image whose single layer holds the disk at
// /disk/disk.img — the KubeVirt containerDisk contract. The emitted image is saved to an
// OCI layout and the layer tar inspected directly (the scratch image has no shell to run
// `find` in). Skips when the engine is absent OR installed-but-unusable (see engineUsable).
func TestEmitVmBoxAtContainerDiskPathLive(t *testing.T) {
	isolateDaemonRoots(t)
	requireUsableEngine(t)
	requireBuildkitDrive(t)

	diskPath := filepath.Join(t.TempDir(), "disk.qcow2")
	if err := os.WriteFile(diskPath, []byte("qcow2-fixture-payload"), 0o644); err != nil {
		t.Fatalf("writing fixture disk: %v", err)
	}
	meta := &spec.VmBoxMetadata{Version: "0.2026269.0"}
	ref := "localhost/vm-box-containerdisk-live:" + strconv.FormatInt(time.Now().UnixNano(), 10)
	t.Cleanup(func() { _ = exec.Command("podman", "rmi", "-f", ref).Run() })

	if err := EmitVmBoxAt(context.Background(), "podman", ref, meta, diskPath, ContainerDiskPath); err != nil {
		t.Fatalf("EmitVmBoxAt(context.Background(), ContainerDiskPath): %v", err)
	}

	// Save the emitted image as an OCI layout and read the layer tar's entry names.
	layout := t.TempDir()
	if out, err := exec.Command("podman", "save", "--format", "oci-dir", "-o", layout, ref).CombinedOutput(); err != nil {
		t.Fatalf("podman save: %v\n%s", err, out)
	}
	names := layerEntryNames(t, layout)
	if !contains(names, "disk/disk.img") {
		t.Errorf("the emitted containerDisk layer does not hold disk/disk.img; entries: %v", names)
	}
	if contains(names, "disk.qcow2") {
		t.Errorf("the containerDisk payload must NOT carry the VM-box default disk.qcow2; entries: %v", names)
	}
}

// layerEntryNames returns the tar entry names of the single layer blob in an OCI image
// layout directory (podman save --format oci-dir lays blobs under blobs/<algorithm>/).
func layerEntryNames(t *testing.T, dir string) []string {
	t.Helper()
	for _, blobDir := range []string{filepath.Join(dir, "blobs", "sha256"), filepath.Join(dir, "blobs"), dir} {
		entries, err := os.ReadDir(blobDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			f, err := os.Open(filepath.Join(blobDir, e.Name()))
			if err != nil {
				continue
			}
			names, ok := tarNames(f)
			_ = f.Close()
			if ok && len(names) > 0 {
				return names
			}
		}
	}
	t.Fatalf("no tar layer found in OCI layout %s", dir)
	return nil
}

// tarNames reads a (possibly gzip-compressed) tar stream's entry names; ok=false when the
// stream is not a tar.
func tarNames(r io.Reader) ([]string, bool) {
	br := bufio.NewReader(r)
	head, _ := br.Peek(2)
	var src io.Reader = br
	if len(head) == 2 && head[0] == 0x1f && head[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, false
		}
		defer func() { _ = gz.Close() }()
		src = gz
	}
	tr := tar.NewReader(src)
	var names []string
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, hdr.Name)
	}
	return names, len(names) > 0
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// TestRepoLeafIsTheRepoNotTheTag: the ai.opencharly.box retention value must be the
// repository LEAF, never the tag — the bug found live on the first fix attempt
// (`spec.LeafName` split on the CalVer dots and yielded the tag; opencharly/charly#808).
func TestRepoLeafIsTheRepoNotTheTag(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"localhost/charly-check-kubevirt-vm-box:2026.279.1211", "charly-check-kubevirt-vm-box"},
		{"localhost/charly-check-kubevirt-vm-box:latest", "charly-check-kubevirt-vm-box"},
		{"ghcr.io/opencharly/fedora-nonfree:2026.180.1200", "fedora-nonfree"},
		{"localhost:5000/repo/box", "box"}, // a registry port is not a tag
		{"fedora", "fedora"},               // bare
		{"fedora:latest", "fedora"},
	} {
		if got := repoLeaf(tc.in); got != tc.want {
			t.Errorf("repoLeaf(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestRenderVmBoxContainerfilePaths pins the in-image path contract both callers depend
// on: EmitVmBox writes /disk.qcow2 (the charly VM-box reader's path) and EmitVmBoxAt
// writes whatever the caller names — for a KubeVirt containerDisk / Cua Fleet payload,
// /disk/disk.img (the directory KubeVirt scans). Pure: no container engine.
func TestRenderVmBoxContainerfilePaths(t *testing.T) {
	meta := &spec.VmBoxMetadata{Version: "0.2026269.0"}
	j, _ := json.Marshal(meta)

	vmBox := renderVmBoxContainerfile([]vmBoxCopy{{contextName: "disk.qcow2", inImage: VmBoxDiskPath}}, j, meta, "my-box")
	if !strings.Contains(vmBox, "COPY disk.qcow2 /disk.qcow2\n") {
		t.Errorf("the default VM-box render must COPY to %s; got:\n%s", VmBoxDiskPath, vmBox)
	}
	if strings.Contains(vmBox, ContainerDiskPath) {
		t.Errorf("the default VM-box render must NOT carry the containerDisk path:\n%s", vmBox)
	}
	// The retention-group label must be present: without it the emitted tag is invisible
	// to local-image retention and grows unbounded (opencharly/charly#808).
	if !strings.Contains(vmBox, "LABEL "+spec.LabelBox+"=\"my-box\"") {
		t.Errorf("the VM-box render must stamp %s=<leaf> so retention can reclaim the tag:\n%s", spec.LabelBox, vmBox)
	}

	cd := renderVmBoxContainerfile([]vmBoxCopy{{contextName: "disk.img", inImage: ContainerDiskPath}}, j, meta, "my-box")
	if !strings.Contains(cd, "COPY disk.img /disk/disk.img\n") {
		t.Errorf("the containerDisk render must COPY to %s; got:\n%s", ContainerDiskPath, cd)
	}
	if strings.Contains(cd, VmBoxDiskPath) {
		t.Errorf("the containerDisk render must NOT carry the VM-box path:\n%s", cd)
	}

	// The MICROVM shape: one COPY per artefact, at the shipped microVM paths, and neither of
	// the single-disk paths — a box that carried the wrong destination would let the VMM boot
	// a path that is not there.
	micro := renderVmBoxContainerfile([]vmBoxCopy{
		{contextName: "rootfs.img", inImage: MicroVMRootfsPath},
		{contextName: "vmlinux", inImage: MicroVMKernelPath},
	}, j, meta, "my-box")
	if !strings.Contains(micro, "COPY rootfs.img /rootfs.img\n") {
		t.Errorf("the microVM render must COPY the root drive to %s; got:\n%s", MicroVMRootfsPath, micro)
	}
	if !strings.Contains(micro, "COPY vmlinux /vmlinux\n") {
		t.Errorf("the microVM render must COPY the kernel to %s; got:\n%s", MicroVMKernelPath, micro)
	}
	if strings.Contains(micro, VmBoxDiskPath) || strings.Contains(micro, ContainerDiskPath) {
		t.Errorf("the microVM render must NOT carry either single-disk path:\n%s", micro)
	}
}

// TestEmitVmBoxMicroVM_Guards — the microVM entry point's deterministic guards, with no engine:
// nil metadata is refused, and an artefact that does not exist is refused BEFORE anything is
// staged. The last assertion is the one that matters most: a FAILED emit must leave the caller's
// metadata untouched, because the emitter records only the layout it actually wrote — a box that
// was never built must not be described by a label.
func TestEmitVmBoxMicroVM_Guards(t *testing.T) {
	dir := t.TempDir()
	rootfs := filepath.Join(dir, "rootfs.img")
	if err := os.WriteFile(rootfs, []byte{1}, 0o644); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(dir, "not-there.vmlinux")
	meta := &spec.VmBoxMetadata{Distro: "ubuntu"}

	if err := EmitVmBoxMicroVM(context.Background(), "podman", "localhost/x:t", nil, rootfs, rootfs); err == nil {
		t.Error("EmitVmBoxMicroVM accepted nil metadata")
	}

	if err := EmitVmBoxMicroVM(context.Background(), "podman", "localhost/x:t", meta, rootfs, missing); err == nil {
		t.Error("EmitVmBoxMicroVM accepted a kernel artefact that does not exist")
	}

	if meta.Artifacts != (spec.VmBoxArtifacts{}) {
		t.Errorf("a FAILED emit recorded a layout (%+v); the label must never describe a box that was not built", meta.Artifacts)
	}
}

// TestEmitVmBoxAtRejectsRelativePath — the in-image path is a container-absolute path; a
// relative one would land relative to the container root only by buildah accident.
func TestEmitVmBoxAtRejectsRelativePath(t *testing.T) {
	meta := &spec.VmBoxMetadata{Version: "0.2026269.0"}
	disk := filepath.Join(t.TempDir(), "d.qcow2")
	if err := os.WriteFile(disk, []byte{1}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EmitVmBoxAt(context.Background(), "podman", "localhost/x:t", meta, disk, "disk/disk.img"); err == nil {
		t.Error("EmitVmBoxAt accepted a relative in-image path; it must be absolute")
	}
}

// TestEmitVmBoxAtRejectsUnsafePath — the destination is written UNQUOTED into the
// generated Containerfile, so a whitespace/control character is a build-instruction
// injection surface (`/disk/x\nRUN <cmd>`). Every such value must be REJECTED, not emitted.
func TestEmitVmBoxAtRejectsUnsafePath(t *testing.T) {
	meta := &spec.VmBoxMetadata{Version: "0.2026269.0"}
	disk := filepath.Join(t.TempDir(), "d.qcow2")
	if err := os.WriteFile(disk, []byte{1}, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"/disk/x\nRUN echo pwned", // newline → extra instruction
		"/disk/disk.img extra",    // space → extra COPY source token
		"/disk/tab\timg",          // tab
		"/disk/$(whoami).img",     // shell-ish (rejected by the charset)
		"/",                       // root alone is not a file path
		"",                        // empty
		"/disk/disk.img\"",        // quote
		"/disk/disk.img;rm -rf /", // semicolon
	} {
		if err := EmitVmBoxAt(context.Background(), "podman", "localhost/x:t", meta, disk, bad); err == nil {
			t.Errorf("EmitVmBoxAt accepted unsafe in-image path %q", bad)
		}
	}
	// And the valid chars are accepted (no false rejection of the shipped paths).
	for _, ok := range []string{"/disk/disk.img", "/custom-disk-path/fedora25.qcow2", "/a_b/c-d+e.f"} {
		if !validInImagePath(ok) {
			t.Errorf("validInImagePath rejected the valid path %q", ok)
		}
	}
}
