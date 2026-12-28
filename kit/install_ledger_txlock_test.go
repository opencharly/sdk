package kit

import (
	"testing"
	"time"
)

// The ledger TRANSACTION lock (AcquireLedgerLock — held for a WHOLE deploy del/add, minutes, network
// fetches included) and the per-host charly.yml read-modify-write lock (paths.LockFile — the brief
// exclusion shared by writeLedger and deploykit.MutateDeployConfig/SaveDeployConfig) are two files.
// flock is per-open-file-description, so two acquires of one path in ONE process conflict: with one
// file for both, every config write inside a transaction would wait for the transaction's own lock
// until perhost.LockWait, and fail.

// TestTxLockDoesNotSelfConflictWithConfigLock: holding the ledger TRANSACTION lock does not make an
// acquire of the config read-modify-write lock in the same process fail. With one file for both
// locks the second, non-blocking acquire returns ErrLockBusy.
func TestTxLockDoesNotSelfConflictWithConfigLock(t *testing.T) {
	paths := writeLedgerFixture(t, "version: \"1\"\n")
	txLock, err := AcquireLedgerLock(paths)
	if err != nil {
		t.Fatalf("acquire transaction lock: %v", err)
	}
	defer func() { _ = txLock.Release() }()

	release, err := AcquireFileLock(paths.LockFile, false)
	if err != nil {
		t.Fatalf("config RMW lock busy while ONLY the transaction lock is held — the deploy-del self-deadlock precondition is back: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release config lock: %v", err)
	}
}

// TestLedgerTxLockPath_IsDedicated pins the path shape: the transaction lock file is its OWN
// file, never the config RMW lock path (see the deadlock regression above).
func TestLedgerTxLockPath_IsDedicated(t *testing.T) {
	paths := writeLedgerFixture(t, "version: \"1\"\n")
	tx := LedgerTxLockPath(paths)
	if tx == paths.LockFile {
		t.Fatalf("transaction lock path %q must differ from the config RMW lock path", tx)
	}
	if want := paths.ConfigFile + ".ledger.lock"; tx != want {
		t.Fatalf("transaction lock path = %q, want %q", tx, want)
	}
}

// TestAcquireLedgerLock_ExcludesPeers pins that the dedicated file did not dilute the
// transaction lock's OWN mutual exclusion: a second AcquireLedgerLock must not complete while
// the first is held, and must complete promptly after Release.
func TestAcquireLedgerLock_ExcludesPeers(t *testing.T) {
	paths := writeLedgerFixture(t, "version: \"1\"\n")
	first, err := AcquireLedgerLock(paths)
	if err != nil {
		t.Fatalf("acquire first transaction lock: %v", err)
	}

	acquired := make(chan *LedgerLock, 1)
	go func() {
		second, aerr := AcquireLedgerLock(paths)
		if aerr != nil {
			t.Errorf("second acquire: %v", aerr)
			acquired <- nil
			return
		}
		acquired <- second
	}()

	select {
	case second := <-acquired:
		if second != nil {
			t.Fatal("second AcquireLedgerLock completed while the first was held — transaction exclusion lost")
		}
		return
	case <-time.After(300 * time.Millisecond):
		// still blocked — correct
	}

	if err := first.Release(); err != nil {
		t.Fatalf("release first: %v", err)
	}
	select {
	case second := <-acquired:
		if second == nil {
			t.Fatal("peer acquire errored")
		}
		_ = second.Release()
	case <-time.After(5 * time.Second):
		t.Fatal("peer acquire did not complete after Release")
	}
}
