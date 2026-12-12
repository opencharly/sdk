package deploykit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/lock"
)

// volume_lease.go — D-VOL-6's writer lease. A writable mount takes a lease on its volume in the
// volume's lease mode: `exclusive` admits one writer, `shared` admits many, and a
// `writable: false` mount takes a reader's lease that conflicts with no one. A conflict is a
// refusal naming both deployments (D-HW-8); a caller that prefers to queue asks for a bounded
// readiness wait (D-LAW-5), never a sleep-and-retry of its own.
//
// The lock itself is the shared spec/lock primitive: a kernel flock whose waiter is bounded,
// reports what it is waiting on, and names the holder when it gives up. This file adds only the
// volume's lease PATH, the lease-mode policy and the deployment identity a refusal carries.

// Volume lease modes — #VolumeFields.lease / #MountPoint.lease (D-VOL-6).
const (
	VolumeLeaseShared    = "shared"
	VolumeLeaseExclusive = "exclusive"
)

// DefaultVolumeLease is the lease an unwritten mode takes: #MountPoint.lease's schema default, one
// writer unless the box declares concurrent writers safe (D-VOL-6).
const DefaultVolumeLease = VolumeLeaseExclusive

// VolumeLeaseConflictError is an exclusive lease refused because another deployment holds it.
// It names the volume, the requester and the current holder — D-HW-8's "naming both
// deployments" — and unwraps to lock.ErrLockBusy so a caller can test the contention with
// errors.Is.
type VolumeLeaseConflictError struct {
	Volume    string
	Requester string
	Holder    string
	Cause     error
}

func (e *VolumeLeaseConflictError) Error() string {
	msg := fmt.Sprintf("volume %q is lease-exclusive: deployment %q cannot take the writer lease while %q holds it", e.Volume, e.Requester, e.Holder)
	if e.Cause != nil {
		return msg + ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap reports the shared lock's contention sentinel.
func (e *VolumeLeaseConflictError) Unwrap() error { return lock.ErrLockBusy }

// VolumeLeaseRequest is one mount's lease request.
type VolumeLeaseRequest struct {
	// LeaseRoot is the state root the volume's lease file lives under.
	LeaseRoot string
	// Volume is the realized volume name (D-VOL-3).
	Volume string
	// Mode is the volume's lease mode: shared (the schema default) or exclusive.
	Mode string
	// Writable is false for a `writable: false` mount, whose reader's lease conflicts with no one.
	Writable bool
	// Holder names the deployment taking the lease; an exclusive refusal names it and the holder.
	Holder string
	// Wait is the bounded readiness wait for a contended exclusive lease (D-LAW-5).
	// Zero refuses at once; a positive value queues until the deadline, then refuses.
	Wait time.Duration
}

// VolumeWriterLease is one acquired lease. Release is idempotent.
type VolumeWriterLease struct {
	release func() error
	path    string
}

// Path is the lease file of an exclusive writer lease, which the deployment's holder keeps while
// its container runs; empty for a lease that conflicts with no one.
func (l *VolumeWriterLease) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Release drops the lease. It is safe to call more than once and on a no-op lease.
func (l *VolumeWriterLease) Release() error {
	if l == nil || l.release == nil {
		return nil
	}
	return l.release()
}

// VolumeLeasePath is the lease file for a volume under leaseRoot. It is keyed by the realized
// name (D-VOL-3), so two deployments that name one volume contend on one file.
func VolumeLeasePath(leaseRoot, volume string) string {
	return filepath.Join(leaseRoot, "volume", kit.SanitizeDeployName(volume)+".lease")
}

// AcquireVolumeWriterLease takes the lease a writable mount needs (D-VOL-6).
//
// A reader (`Writable: false`) and a shared-mode writer conflict with no one, so both return a
// no-op lease. An exclusive-mode writer takes the shared non-blocking flock: it is refused at
// once (Wait 0) or queues under the lock's bounded readiness wait (Wait > 0), and either refusal
// names both deployments.
func AcquireVolumeWriterLease(req VolumeLeaseRequest) (*VolumeWriterLease, error) {
	if !req.Writable {
		return &VolumeWriterLease{}, nil
	}
	mode := req.Mode
	if mode == "" {
		mode = DefaultVolumeLease
	}
	switch mode {
	case VolumeLeaseShared:
		return &VolumeWriterLease{}, nil
	case VolumeLeaseExclusive:
	default:
		return nil, fmt.Errorf("volume lease: unknown mode %q (want shared or exclusive)", req.Mode)
	}
	if req.LeaseRoot == "" {
		return nil, fmt.Errorf("volume lease: LeaseRoot is empty")
	}
	if req.Volume == "" {
		return nil, fmt.Errorf("volume lease: the realized volume name is empty")
	}
	if req.Holder == "" {
		return nil, fmt.Errorf("volume lease: Holder is empty, so a refusal could not name the deployment")
	}

	lockPath := VolumeLeasePath(req.LeaseRoot, req.Volume)
	release, err := lock.AcquireFileLock(lockPath, false)
	if err != nil {
		if !errors.Is(err, lock.ErrLockBusy) {
			return nil, fmt.Errorf("volume lease %s: %w", lockPath, err)
		}
		// The deployment's own holder has it: its running container is the writer, and
		// configuring that deployment again is no second writer.
		if heldBy(lockPath, req.Holder) {
			return &VolumeWriterLease{path: lockPath}, nil
		}
		if req.Wait <= 0 {
			return nil, leaseConflict(req, lockPath, err)
		}
		release, err = lock.AcquireFileLockWithin(lockPath, true, req.Wait)
		if err != nil {
			return nil, leaseConflict(req, lockPath, err)
		}
	}

	holderPath := lockPath + ".holder"
	if err := os.WriteFile(holderPath, []byte(req.Holder+"\n"), 0o644); err != nil {
		_ = release()
		return nil, fmt.Errorf("volume lease %s: record the holder: %w", lockPath, err)
	}
	var once sync.Once
	return &VolumeWriterLease{path: lockPath, release: func() error {
		var relErr error
		once.Do(func() {
			_ = os.Remove(holderPath)
			relErr = release()
		})
		return relErr
	}}, nil
}

// heldBy reports whether the lease's record says holder's own running holder has it.
func heldBy(lockPath, holder string) bool {
	b, err := os.ReadFile(lockPath + ".holder")
	return err == nil && string(b) == holder+"\n"+volumeLeaseHeld+"\n"
}

// leaseConflict builds the refusal, reading the holder the current writer recorded.
func leaseConflict(req VolumeLeaseRequest, lockPath string, cause error) error {
	holder := "an unidentified deployment"
	if b, err := os.ReadFile(lockPath + ".holder"); err == nil {
		first, _, _ := strings.Cut(string(b), "\n")
		if name := strings.TrimSpace(first); name != "" {
			holder = name
		}
	}
	return &VolumeLeaseConflictError{Volume: req.Volume, Requester: req.Holder, Holder: holder, Cause: cause}
}
