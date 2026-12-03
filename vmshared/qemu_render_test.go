package vmshared

import (
	"strings"
	"testing"
)

// TestRenderQemuNic_ForwardsFromResolvedRtOnly proves the qemu renderer emits forwards
// ONLY from the RESOLVED rt.ExtraPortForwards (the deployment's realized publications,
// D-PUB-3) and rt.SSHPort — the spec=intent / rt=resolved rule.
func TestRenderQemuNic_ForwardsFromResolvedRtOnly(t *testing.T) {
	spec := &VmSpec{
		Network: &VmNetwork{Mode: "user"},
	}
	rt := VmRuntimeParams{
		SSHPort: 2299,
		// The orchestrator realized the publication and passes the concrete strings
		// here. This is the ONLY forward source the renderer reads.
		ExtraPortForwards: []string{"45000:6443"},
	}
	args := strings.Join(renderQemuNic(spec, rt), " ")

	if !strings.Contains(args, "hostfwd=tcp::2299-:22") {
		t.Errorf("ssh forward missing; got %q", args)
	}
	if !strings.Contains(args, "hostfwd=tcp::45000-:6443") {
		t.Errorf("resolved rt.ExtraPortForwards not rendered; got %q", args)
	}
}

// TestRenderQemuArgv_BalloonReportsFreePages proves a declared virtio balloon is rendered with
// free-page-reporting on, so the guest returns freed memory to the host (opencharly/sdk#715).
func TestRenderQemuArgv_BalloonReportsFreePages(t *testing.T) {
	spec := &VmSpec{
		Network: &VmNetwork{Mode: "user"},
		Libvirt: &LibvirtDomain{Devices: &LibvirtDevices{MemBalloon: &LibvirtMemBalloon{Model: "virtio"}}},
	}
	args := strings.Join(RenderQemuArgv(spec, VmRuntimeParams{}, QemuRuntimePaths{}), " ")
	if !strings.Contains(args, "-device virtio-balloon-pci,free-page-reporting=on") {
		t.Errorf("virtio balloon rendered without free-page-reporting=on; got %q", args)
	}
}
