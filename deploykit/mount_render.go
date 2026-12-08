package deploykit

import (
	"fmt"
	"os"
	"strings"

	"github.com/opencharly/spec/spec"
)

// mount_render.go — the kind-blind renderer of one realized mount, the surface deploy-pod and
// deploy-vm consume (D-VOL-6): the backing source, the container/guest path, the read-only flag
// the backing ENFORCES, and the SELinux label the host's own state requires. A read-only mount
// is rendered read-only, never only declared; an exclusive volume's content is labelled private
// (`:Z`) and a shared one shared (`:z`) when SELinux is enabled.

// SELinux mount labels. A private label (`:Z`) claims the content for one container; a shared
// label (`:z`) declares it relabelled for several.
const (
	SELinuxLabelShared  = "z"
	SELinuxLabelPrivate = "Z"
)

// selinuxEnforcePath is the kernel's SELinux interface; its presence means SELinux is enabled.
const selinuxEnforcePath = "/sys/fs/selinux/enforce"

// MountRenderInput is one resolved mount ready to render.
type MountRenderInput struct {
	// Source is the realized engine volume name or the host path, per Backing.
	Source string
	// Target is the container or guest path.
	Target string
	// Backing is the volume backing word: volume (default), bind or encrypted.
	Backing string
	// Shared is the volume's sharing: several deployments mount it.
	Shared bool
	// ReadOnly is the enforced read-only flag (a writable: false mount, or host files the
	// workload must never write).
	ReadOnly bool
}

// MountRenderOptions carries the host state the renderer cannot read by itself.
type MountRenderOptions struct {
	// SELinux is the host's SELinux state; see HostSELinuxEnabled.
	SELinux bool
}

// RenderedMount is one mount a deploy engine renders (a podman Volume= line, a vm share).
type RenderedMount struct {
	Source       string
	Target       string
	Backing      string
	ReadOnly     bool
	SELinuxLabel string
}

// RenderMount renders one mount. The read-only flag is carried into the options so the backing
// enforces it; the SELinux label follows the host state and the volume's sharing.
func RenderMount(in MountRenderInput, opts MountRenderOptions) (RenderedMount, error) {
	if in.Source == "" {
		return RenderedMount{}, fmt.Errorf("mount render: the source is empty")
	}
	if in.Target == "" {
		return RenderedMount{}, fmt.Errorf("mount render: mount %s has no target path", in.Source)
	}
	backing := in.Backing
	if backing == "" {
		backing = VolumeBackingNamed
	}
	switch backing {
	case VolumeBackingNamed, VolumeBackingBind, VolumeBackingEncrypted:
	default:
		return RenderedMount{}, fmt.Errorf("mount render: unknown backing %q", in.Backing)
	}
	label := ""
	if opts.SELinux {
		if in.Shared {
			label = SELinuxLabelShared
		} else {
			label = SELinuxLabelPrivate
		}
	}
	return RenderedMount{
		Source:       in.Source,
		Target:       in.Target,
		Backing:      backing,
		ReadOnly:     in.ReadOnly,
		SELinuxLabel: label,
	}, nil
}

// RenderNamedVolume renders an engine-backed named volume mount.
func RenderNamedVolume(vol VolumeMount, opts MountRenderOptions) (RenderedMount, error) {
	return RenderMount(MountRenderInput{
		Source:  vol.VolumeName,
		Target:  vol.ContainerPath,
		Backing: VolumeBackingNamed,
		Shared:  EffectiveVolumeSharing(vol.Sharing) == VolumeLeaseShared,
	}, opts)
}

// RenderBindMount renders a resolved bind or encrypted mount.
func RenderBindMount(bm ResolvedBindMount, opts MountRenderOptions) (RenderedMount, error) {
	backing := VolumeBackingBind
	if bm.Encrypted {
		backing = VolumeBackingEncrypted
	}
	return RenderMount(MountRenderInput{
		Source:   bm.HostPath,
		Target:   bm.ContPath,
		Backing:  backing,
		Shared:   bm.Shared,
		ReadOnly: bm.ReadOnly,
	}, opts)
}

// Options returns the mount options a container engine applies, in the order a podman `-v`
// option list takes them: the SELinux label, then `ro`.
func (r RenderedMount) Options() []string {
	var opts []string
	if r.SELinuxLabel != "" {
		opts = append(opts, r.SELinuxLabel)
	}
	if r.ReadOnly {
		opts = append(opts, "ro")
	}
	return opts
}

// PodmanArg renders the mount as `source:target[:opt,opt]` — the body of a quadlet `Volume=`
// line, shared by every podman-backed deploy target.
func (r RenderedMount) PodmanArg() string {
	arg := r.Source + ":" + r.Target
	if opts := r.Options(); len(opts) > 0 {
		arg += ":" + strings.Join(opts, ",")
	}
	return arg
}

// MountWritable reports whether an authored #Mount writes: absent means writable, and an
// explicit false is the read-only mount D-VOL-6 names.
func MountWritable(mount spec.Mount) bool {
	return mount.Writable == nil || *mount.Writable
}

// HostSELinuxEnabled reports whether the host has SELinux enabled, from the kernel's own
// interface. A host without selinuxfs renders no label.
func HostSELinuxEnabled() bool { return selinuxEnabledAt(selinuxEnforcePath) }

// selinuxEnabledAt is the probe HostSELinuxEnabled uses, split out so a fixture can prove both
// answers.
func selinuxEnabledAt(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
