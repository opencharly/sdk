package buildkit

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/opencharly/spec/spec"
)

// privileged_runner_test.go — coverage for the pure pieces of the shared privileged-container
// exec primitive, and for the argv RunPrivileged hands its runner and the stop its shutdown hook
// runs, both observed through a fake runner (CHARLY_PRIV_RUNNER). The container itself — a real
// `podman run --privileged` (pacstrap/debootstrap/bootc-install), which needs a live container
// engine and root-capable namespace behavior no hermetic unit test can fake honestly — is
// integration-covered by the check-bed roster's arch-pacstrap privileged-bootstrap build (R10).

func TestCopyFileBytes(t *testing.T) {
	t.Run("round-trips real file bytes through a temp dir", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.bin")
		dst := filepath.Join(dir, "sub", "dst.bin")
		want := []byte("charly privileged bootstrap payload\x00\x01\x02")
		if err := os.WriteFile(src, want, 0o600); err != nil {
			t.Fatalf("seeding src: %v", err)
		}
		// CopyFileBytes must NOT create the destination's parent dir itself — mirroring
		// RunPrivileged's own contract, which calls os.MkdirAll(filepath.Dir(OutputDest))
		// before invoking this helper. Prove that by pre-creating it here.
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatalf("seeding dst dir: %v", err)
		}
		if err := CopyFileBytes(src, dst); err != nil {
			t.Fatalf("CopyFileBytes: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("reading dst: %v", err)
		}
		if string(got) != string(want) {
			t.Errorf("round-tripped content = %q, want %q", got, want)
		}
		info, err := os.Stat(dst)
		if err != nil {
			t.Fatalf("stat dst: %v", err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Errorf("dst perm = %o, want 0644 (CopyFileBytes' documented WriteFile mode)", info.Mode().Perm())
		}
	})

	t.Run("missing source file surfaces the read error", func(t *testing.T) {
		dir := t.TempDir()
		err := CopyFileBytes(filepath.Join(dir, "does-not-exist"), filepath.Join(dir, "dst"))
		if err == nil {
			t.Fatal("expected an error for a missing source file")
		}
	})
}

func TestCheckFreeSpace(t *testing.T) {
	dir := t.TempDir()

	t.Run("zero min is a no-op", func(t *testing.T) {
		if err := checkFreeSpace(dir, 0); err != nil {
			t.Errorf("checkFreeSpace(dir, 0) = %v, want nil", err)
		}
		if err := checkFreeSpace(dir, -1); err != nil {
			t.Errorf("checkFreeSpace(dir, -1) = %v, want nil", err)
		}
	})

	t.Run("small min passes on a real filesystem", func(t *testing.T) {
		if err := checkFreeSpace(dir, 1<<20); err != nil {
			t.Errorf("checkFreeSpace(dir, 1MiB) = %v, want nil (temp dir has free space)", err)
		}
	})

	t.Run("impossible min fails with the actionable error", func(t *testing.T) {
		err := checkFreeSpace(dir, 1<<60)
		if err == nil {
			t.Fatal("expected an error for an impossible free-space requirement")
		}
		msg := err.Error()
		for _, want := range []string{"insufficient free space on", "GiB free", "GiB required", "free disk space and retry"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing expected fragment %q", msg, want)
			}
		}
	})
}

func TestRenderBootstrapScript(t *testing.T) {
	t.Run("resolves ctx fields + funcs into the rendered script", func(t *testing.T) {
		builder := &BuilderDef{
			Inline: true,
			Phases: &spec.PhaseSet{
				Install: &spec.PhaseTemplates{Container: `home={{.Home}} pkgs={{join .Packages ","}} q={{quote .Quoted}}`},
			},
		}
		ctx := struct {
			Home     string
			Packages []string
			Quoted   string
		}{
			Home:     "/root",
			Packages: []string{"base", "linux", "sudo"},
			Quoted:   "a b",
		}
		got, err := RenderBootstrapScript(builder, ctx)
		if err != nil {
			t.Fatalf("RenderBootstrapScript: %v", err)
		}
		want := `home=/root pkgs=base,linux,sudo q="a b"`
		if got != want {
			t.Errorf("RenderBootstrapScript = %q, want %q", got, want)
		}
	})

	t.Run("uses the phase.install.container template", func(t *testing.T) {
		builder := &BuilderDef{
			Inline: true,
			Phases: &spec.PhaseSet{
				Install: &spec.PhaseTemplates{Container: "phased={{.X}}"},
			},
		}
		ctx := struct{ X string }{X: "v"}
		got, err := RenderBootstrapScript(builder, ctx)
		if err != nil {
			t.Fatalf("RenderBootstrapScript: %v", err)
		}
		if got != "phased=v" {
			t.Errorf("RenderBootstrapScript = %q, want %q (phase template must win)", got, "phased=v")
		}
	})

	t.Run("no install template at all is an error", func(t *testing.T) {
		builder := &BuilderDef{}
		_, err := RenderBootstrapScript(builder, struct{}{})
		if err == nil {
			t.Fatal("expected an error for a builder with no phase.install.container template")
		}
		if !strings.Contains(err.Error(), "no phase.install.container template") {
			t.Errorf("error %q missing expected diagnostic text", err.Error())
		}
	})

	t.Run("the phase cell is authoritative regardless of Inline", func(t *testing.T) {
		// RenderBootstrapScript reads the phase.install.container cell — the single
		// source of truth since the legacy install_template field was removed (R5).
		// Multi-stage builders simply never reach this renderer (their callers guard
		// on Inline); a non-inline builder that carries a cell renders it.
		builder := &BuilderDef{
			Phases: &spec.PhaseSet{
				Install: &spec.PhaseTemplates{Container: "cell={{.X}}"},
			},
		}
		got, err := RenderBootstrapScript(builder, struct{ X string }{X: "v"})
		if err != nil {
			t.Fatalf("RenderBootstrapScript: %v", err)
		}
		if got != "cell=v" {
			t.Errorf("RenderBootstrapScript = %q, want %q", got, "cell=v")
		}
	})

	t.Run("malformed template text is a parse error", func(t *testing.T) {
		builder := &BuilderDef{Inline: true, Phases: &spec.PhaseSet{Install: &spec.PhaseTemplates{Container: "{{ .Unclosed "}}}
		_, err := RenderBootstrapScript(builder, struct{}{})
		if err == nil {
			t.Fatal("expected a template parse error")
		}
		if !strings.Contains(err.Error(), "parsing bootstrap script template") {
			t.Errorf("error %q missing expected diagnostic text", err.Error())
		}
	})

	t.Run("referencing a field absent from ctx is an execute error", func(t *testing.T) {
		builder := &BuilderDef{Inline: true, Phases: &spec.PhaseSet{Install: &spec.PhaseTemplates{Container: "{{.NoSuchField}}"}}}
		ctx := struct{ Present string }{Present: "x"}
		_, err := RenderBootstrapScript(builder, ctx)
		if err == nil {
			t.Fatal("expected a template execute error for a missing field")
		}
		if !strings.Contains(err.Error(), "rendering bootstrap script") {
			t.Errorf("error %q missing expected diagnostic text", err.Error())
		}
	})
}

// TestFreeSpaceArithmeticIs32BitSafe pins the fix for opencharly/sdk#262: the
// free-space product must convert BOTH Statfs_t operands to int64. On 32-bit
// targets (linux/arm, linux/386) Statfs_t.Bsize is int32, so `int64(st.Bavail)
// * st.Bsize` is a compile error and the whole module fails to build there.
//
// A test cannot observe a compile failure of its own package, so this pins the
// invariant from the source side: the only free-space multiplication in
// buildkit must cast both operands. It is a guard against a future refactor
// reintroducing the mixed-type form.
func TestFreeSpaceArithmeticIs32BitSafe(t *testing.T) {
	const file = "privileged_runner.go"
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	text := string(src)
	if strings.Contains(text, "int64(st.Bavail) * st.Bsize") {
		t.Error("privileged_runner.go multiplies int64 by a possibly-int32 Statfs_t field; convert BOTH operands (int64(st.Bsize)) — see opencharly/sdk#262")
	}
	if !strings.Contains(text, "int64(st.Bavail) * int64(st.Bsize)") {
		t.Errorf("%s no longer contains the 32-bit-safe free-space product; if the expression moved, move this guard with it", file)
	}
}

// fakeRunner writes a runner script that appends its argv, one call per line, to the returned
// log path.
func fakeRunner(t *testing.T) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "argv.log")
	bin = filepath.Join(dir, "podman")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" >> "+log+"\ncat > /dev/null\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

// RunPrivileged names its container, so a shutdown can stop it by that name.
func TestRunPrivilegedNamesItsContainer(t *testing.T) {
	bin, log := fakeRunner(t)
	t.Setenv("CHARLY_PRIV_RUNNER", bin)
	if err := RunPrivileged(PrivilegedRun{Image: "localhost/builder:1", Script: "true\n"}); err != nil {
		t.Fatalf("RunPrivileged: %v", err)
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^run .* --name charly-priv-[a-z2-7]{16} localhost/builder:1 bash -s\n$`).Match(got) {
		t.Fatalf("runner argv = %q, want a named container before the image", got)
	}
}

// While its run is in flight, the shutdown hook stops the named container, in a session of its
// own; once the run is over, it starts nothing.
func TestStopPrivilegedContainerStopsOnlyARunningContainer(t *testing.T) {
	bin, log := fakeRunner(t)
	running := &atomic.Bool{}
	running.Store(true)
	stop := stopPrivilegedContainer(bin, false, "charly-priv-abc", running)
	if stop == nil {
		t.Fatal("a running container was not stopped")
	}
	if err := stop.Wait(); err != nil {
		t.Fatalf("the stop failed: %v", err)
	}
	if stop.SysProcAttr == nil || !stop.SysProcAttr.Setsid {
		t.Error("the stop does not run in a session of its own")
	}
	got, err := os.ReadFile(log)
	if err != nil || string(got) != "stop charly-priv-abc\n" {
		t.Fatalf("runner argv = %q (%v), want `stop charly-priv-abc`", got, err)
	}
	running.Store(false)
	if again := stopPrivilegedContainer(bin, false, "charly-priv-abc", running); again != nil {
		t.Fatal("a finished run was stopped again")
	}
}

// The bootstrap's network mode must keep the container its own user namespace: pasta reaches the
// mirrors and leaves `mount -t sysfs` possible, where the host's network namespace does not. This
// pins the argv so the flag cannot regress to the one that only works rootful.
func TestRunPrivilegedUsesAPodmanNetworkModeNotHostNet(t *testing.T) {
	bin, log := fakeRunner(t)
	t.Setenv("CHARLY_PRIV_RUNNER", bin)
	if err := RunPrivileged(PrivilegedRun{Image: "localhost/builder:1", Script: "true\n"}); err != nil {
		t.Fatalf("RunPrivileged: %v", err)
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "--network pasta") {
		t.Errorf("runner argv = %q, want --network pasta", got)
	}
	if strings.Contains(string(got), "--net host") {
		t.Errorf("runner argv = %q still carries --net host, which costs the user namespace on a rootless engine", got)
	}
	if strings.Contains(string(got), "/dev:/dev") {
		t.Errorf("runner argv = %q binds the host /dev, which the chroot setup cannot then bind onto the target rootfs", got)
	}
}
