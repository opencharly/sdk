package deploykit

import (
	"errors"
	"testing"
	"time"

	"github.com/opencharly/spec/lock"
)

func leaseRequest(root, volume, holder string) VolumeLeaseRequest {
	return VolumeLeaseRequest{
		LeaseRoot: root,
		Volume:    volume,
		Mode:      VolumeLeaseExclusive,
		Writable:  true,
		Holder:    holder,
	}
}

func TestVolumeWriterLease_SharedAdmitsEveryWriter(t *testing.T) {
	root := t.TempDir()
	for _, holder := range []string{"deploy-a", "deploy-b"} {
		req := leaseRequest(root, "models", holder)
		req.Mode = VolumeLeaseShared
		lease, err := AcquireVolumeWriterLease(req)
		if err != nil {
			t.Fatalf("shared lease for %s: %v", holder, err)
		}
		if err := lease.Release(); err != nil {
			t.Fatalf("release: %v", err)
		}
	}
}

func TestVolumeWriterLease_ReaderConflictsWithNoOne(t *testing.T) {
	root := t.TempDir()
	writer, err := AcquireVolumeWriterLease(leaseRequest(root, "db", "deploy-a"))
	if err != nil {
		t.Fatalf("writer lease: %v", err)
	}
	defer func() { _ = writer.Release() }()

	reader, err := AcquireVolumeWriterLease(VolumeLeaseRequest{
		LeaseRoot: root,
		Volume:    "db",
		Mode:      VolumeLeaseExclusive,
		Writable:  false,
		Holder:    "deploy-b",
	})
	if err != nil {
		t.Fatalf("a reader's lease must conflict with no one: %v", err)
	}
	if err := reader.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestVolumeWriterLease_ExclusiveRefusalNamesBothDeployments(t *testing.T) {
	root := t.TempDir()
	first, err := AcquireVolumeWriterLease(leaseRequest(root, "db", "deploy-a"))
	if err != nil {
		t.Fatalf("first lease: %v", err)
	}
	defer func() { _ = first.Release() }()

	_, err = AcquireVolumeWriterLease(leaseRequest(root, "db", "deploy-b"))
	if err == nil {
		t.Fatal("a second exclusive writer must be refused")
	}
	var conflict *VolumeLeaseConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error = %T %v, want *VolumeLeaseConflictError", err, err)
	}
	if !errors.Is(err, lock.ErrLockBusy) {
		t.Errorf("the refusal must unwrap to lock.ErrLockBusy: %v", err)
	}
	if conflict.Volume != "db" || conflict.Requester != "deploy-b" || conflict.Holder != "deploy-a" {
		t.Errorf("refusal = %+v, want volume db, requester deploy-b, holder deploy-a", conflict)
	}
}

func TestVolumeWriterLease_ExclusiveSerializesUnderBoundedWait(t *testing.T) {
	root := t.TempDir()
	first, err := AcquireVolumeWriterLease(leaseRequest(root, "db", "deploy-a"))
	if err != nil {
		t.Fatalf("first lease: %v", err)
	}

	req := leaseRequest(root, "db", "deploy-b")
	req.Wait = 5 * time.Second
	acquired := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		lease, err := AcquireVolumeWriterLease(req)
		if err == nil {
			err = lease.Release()
		}
		acquired <- err
	}()
	<-started
	// Let the waiter enter the lock's bounded poll before the holder releases (the poll interval
	// is the shared primitive's; this scheduling gap is the test's, not the lease's).
	time.Sleep(150 * time.Millisecond)
	if err := first.Release(); err != nil {
		t.Fatalf("release the first lease: %v", err)
	}
	select {
	case err := <-acquired:
		if err != nil {
			t.Fatalf("the bounded readiness wait did not acquire the lease: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the bounded readiness wait never acquired the released lease")
	}
}

func TestVolumeWriterLease_ReleaseIsIdempotent(t *testing.T) {
	root := t.TempDir()
	lease, err := AcquireVolumeWriterLease(leaseRequest(root, "db", "deploy-a"))
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	if err := lease.Release(); err != nil {
		t.Fatalf("first release: %v", err)
	}
	if err := lease.Release(); err != nil {
		t.Fatalf("second release: %v", err)
	}
}

func TestVolumeWriterLease_Validation(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name string
		req  VolumeLeaseRequest
	}{
		{"unknown mode", VolumeLeaseRequest{LeaseRoot: root, Volume: "db", Mode: "sometimes", Writable: true, Holder: "deploy-a"}},
		{"no root", VolumeLeaseRequest{Volume: "db", Mode: VolumeLeaseExclusive, Writable: true, Holder: "deploy-a"}},
		{"no volume", VolumeLeaseRequest{LeaseRoot: root, Mode: VolumeLeaseExclusive, Writable: true, Holder: "deploy-a"}},
		{"no holder", VolumeLeaseRequest{LeaseRoot: root, Volume: "db", Mode: VolumeLeaseExclusive, Writable: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := AcquireVolumeWriterLease(tc.req); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}
