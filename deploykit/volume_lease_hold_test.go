package deploykit

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/lock"
)

func exclusive(root, volume, holder string) VolumeLeaseRequest {
	return VolumeLeaseRequest{LeaseRoot: root, Volume: volume, Mode: VolumeLeaseExclusive, Writable: true, Holder: holder}
}

// leasePaths is each volume's lease file, its directory made as the resolver's own acquire does.
func leasePaths(t *testing.T, root string, volumes ...string) []string {
	t.Helper()
	paths := make([]string, 0, len(volumes))
	for _, v := range volumes {
		l, err := AcquireVolumeWriterLease(exclusive(root, v, "seed"))
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Release(); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, VolumeLeasePath(root, v))
	}
	return paths
}

// The direct-mode launch holds every lease for as long as the wait on the container runs, after
// the start script has exited, and releases them when it ends. The engine is a stand-in whose
// `wait` blocks on a fifo, so the test ends the "container" when it chooses.
func TestVolumeLeaseStartArgv_HoldsUntilTheContainerEnds(t *testing.T) {
	root := t.TempDir()
	paths := leasePaths(t, root, "charly-db", "charly-queue")
	fifo := filepath.Join(root, "container")
	if out, err := exec.Command("mkfifo", fifo).CombinedOutput(); err != nil {
		t.Skipf("no mkfifo: %v %s", err, out)
	}
	engine := filepath.Join(root, "engine")
	if err := os.WriteFile(engine, []byte("#!/bin/sh\n[ \"$1\" = wait ] && cat "+fifo+" >/dev/null\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	argv := VolumeLeaseStartArgv("app", paths, engine, "charly-app", []string{engine, "run", "-d"})
	if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}

	for _, v := range []string{"charly-db", "charly-queue"} {
		_, err := AcquireVolumeWriterLease(exclusive(root, v, "other"))
		var conflict *VolumeLeaseConflictError
		if !errors.As(err, &conflict) || conflict.Holder != "app" {
			t.Fatalf("%s for another deployment: %v, want a refusal naming app", v, err)
		}
		own, err := AcquireVolumeWriterLease(exclusive(root, v, "app"))
		if err != nil {
			t.Fatalf("%s for the holder's own deployment: %v, want it granted", v, err)
		}
		// The granted lease holds nothing of its own: releasing it leaves the holder's lock.
		if err := own.Release(); err != nil {
			t.Fatalf("%s: release of the granted lease: %v", v, err)
		}
		if _, err := AcquireVolumeWriterLease(exclusive(root, v, "other")); !errors.Is(err, lock.ErrLockBusy) {
			t.Fatalf("%s after that release: %v, want the holder still holding", v, err)
		}
	}

	// End the container: the wait returns and the locks go with it.
	if err := os.WriteFile(fifo, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := lock.AcquireFileLock(paths[0], true)
	if err != nil {
		t.Fatal(err)
	}
	_ = release()
}

// A start refused by a held lease runs nothing.
func TestVolumeLeaseStartArgv_RefusedRunsNothing(t *testing.T) {
	root := t.TempDir()
	held, err := AcquireVolumeWriterLease(exclusive(root, "charly-db", "first"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	ran := filepath.Join(root, "ran")
	argv := VolumeLeaseStartArgv("second", []string{VolumeLeasePath(root, "charly-db")}, "true", "charly-second", []string{"touch", ran})
	if err := exec.Command(argv[0], argv[1:]...).Run(); err == nil {
		t.Fatal("a start over a held lease succeeded")
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the refused start ran the container")
	}
}

func TestVolumeLeaseRunArgv_HoldsUntilTheRunReturns(t *testing.T) {
	root := t.TempDir()
	paths := leasePaths(t, root, "charly-db")
	// The run stands for an attached container: it reports that it started, then waits for input.
	argv := VolumeLeaseRunArgv("app (shell)", paths, []string{"sh", "-c", "echo running; read -r _; exit 7"})
	cmd := exec.Command(argv[0], argv[1:]...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "running\n" {
		t.Fatalf("run output %q, %v", line, err)
	}
	for _, holder := range []string{"app", "other"} {
		_, err := AcquireVolumeWriterLease(exclusive(root, "charly-db", holder))
		var conflict *VolumeLeaseConflictError
		if !errors.As(err, &conflict) || conflict.Holder != "app (shell)" {
			t.Fatalf("%s while the shell runs: %v, want a refusal naming app (shell)", holder, err)
		}
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("run exit: %v, want the run's own 7", err)
	}
	next, err := AcquireVolumeWriterLease(exclusive(root, "charly-db", "app"))
	if err != nil {
		t.Fatalf("after the run returned: %v, want the lease free", err)
	}
	_ = next.Release()
}

func TestLeaseUnits(t *testing.T) {
	unit := GenerateVolumeLeaseUnit("charly-app", "app", []string{"/state/volume/a.lease"})
	for _, want := range []string{"StopWhenUnneeded=yes", "Type=notify", "ExecStart=:flock -w 10 /state/volume/a.lease sh -c ", "systemd-notify --ready"} {
		if !strings.Contains(unit, want) {
			t.Errorf("holder unit lacks %q:\n%s", want, unit)
		}
	}
	quadlet := GenerateQuadlet(QuadletConfig{BoxName: "app", ImageRef: "img", LeaseLocks: []string{"/state/volume/a.lease"}})
	if !strings.Contains(quadlet, "BindsTo=charly-app-lease.service\nAfter=charly-app-lease.service\n") {
		t.Errorf("container unit does not require its holder:\n%s", quadlet)
	}
	if strings.Contains(GenerateQuadlet(QuadletConfig{BoxName: "app", ImageRef: "img"}), "-lease.service") {
		t.Error("a deployment with no exclusive volume requires a holder")
	}
}
