package kit

// vm_domain_lock.go — re-export of the per-libvirt-domain host contention locks for a check
// bed, github.com/opencharly/spec/lock/bed_vm_domain.go. They are pure over a loaded spec.DeployNode
// and read its Descent. New consumers should import spec/lock directly.

import "github.com/opencharly/spec/lock"

// BedVmDomains returns the sorted, deduped libvirt domain names (charly-<from>) a bed's VM(s)
// occupy. Re-exported from lock.BedVmDomains (the body lives there).
var BedVmDomains = lock.BedVmDomains

// AcquireVmDomainLock takes a BLOCKING, host-global advisory lock serializing every check bed
// that occupies the given libvirt domain. Re-exported from lock.AcquireVmDomainLock.
var AcquireVmDomainLock = lock.AcquireVmDomainLock
