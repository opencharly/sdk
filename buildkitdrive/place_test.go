package buildkitdrive

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDirArgsWriteADirectoryAndNameTheStartImage(t *testing.T) {
	layout := t.TempDir()
	for _, name := range []string{"oci-layout", "index.json"} {
		if err := os.WriteFile(filepath.Join(layout, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b := Build{Containerfile: "/work/Containerfile", Context: "/work/context", OCILayouts: []OCILayout{{ID: "start", Dir: layout, Digest: "sha256:ab"}, {ID: "other", Dir: layout}}}
	args, err := b.DirArgs("/work/image")
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(args, " ")
	if want := "--oci-layout start=" + layout + " --opt context:start=oci-layout://start@sha256:ab --oci-layout other=" + layout + " --output type=oci,tar=false,dest=/work/image"; !strings.HasSuffix(line, want) {
		t.Errorf("got %s, want the end %s", line, want)
	}
	if _, err := b.DirArgs(""); err == nil {
		t.Error("a build without a destination is refused")
	}
	if _, err := b.Args("/work/image.tar"); err == nil {
		t.Error("an archive needs the name of its image")
	}
}

func TestAPlaceNamesItsDirectories(t *testing.T) {
	for _, p := range []Place{{}, {Home: "/home/a", Cache: "/cache"}, {Home: "/home/a", Cache: "cache", Runtime: "/run/a"}} {
		if _, err := p.Ensure(t.Context(), DaemonOptions{}); err == nil || !strings.Contains(err.Error(), "absolute") {
			t.Errorf("%+v: %v", p, err)
		}
	}
	if _, err := (Place{}).Run(t.Context(), "no-such-program"); err == nil || !strings.Contains(err.Error(), "this host has no program no-such-program") {
		t.Errorf("got %v", err)
	}
	env, err := Place{Home: "/home/a", Runtime: "/run/a"}.env()
	if err != nil || !slices.Contains(env, "HOME=/home/a") || !slices.Contains(env, "XDG_RUNTIME_DIR=/run/a") || !slices.ContainsFunc(env, func(s string) bool { return strings.HasPrefix(s, "USER=") && s != "USER=" }) {
		t.Errorf("got %v, %v", env, err)
	}
}

// TestADaemonStartsInAnEmptyEnvironment starts a real daemon the way a plugin has to: this process has no variable
// at all (D-PROTO-2).
func TestADaemonStartsInAnEmptyEnvironment(t *testing.T) {
	for _, name := range []string{RootlesskitBinary, DaemonBinary, "buildctl"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("no %s on this host, so no daemon is started: %v", name, err)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp("/var/tmp", "bk") // short, for the socket, and on a disk, for the overlays
	if err != nil {
		t.Fatal(err)
	}
	p := Place{Home: home, Cache: filepath.Join(base, "c"), Runtime: filepath.Join(base, "r")}
	t.Cleanup(func() { end(t, p, base) })
	for _, variable := range os.Environ() {
		name, value, _ := strings.Cut(variable, "=")
		t.Setenv(name, value) // the test's end restores it
	}
	os.Clearenv()
	d, err := p.Ensure(t.Context(), DaemonOptions{MaxParallelism: 2})
	if err != nil {
		t.Fatal(err)
	}
	if d.Socket != filepath.Join(p.Runtime, SocketName) || d.StateRoot != p.StateRoot() || !d.Started {
		t.Errorf("got %+v", d)
	}
}

// end stops the daemon of a place, where one started, and removes its directory. Some of its files belong to the
// accounts of its user namespace.
func end(t *testing.T, p Place, base string) {
	if pid, err := os.ReadFile(filepath.Join(p.Runtime, "rootlesskit-state", "child_pid")); err == nil {
		child, err := strconv.Atoi(strings.TrimSpace(string(pid)))
		if err == nil {
			err = syscall.Kill(child, syscall.SIGTERM)
		}
		if err != nil {
			t.Error(err)
		}
		for syscall.Kill(child, 0) == nil { // it writes until it ends, after its socket is gone
			time.Sleep(20 * time.Millisecond)
		}
	}
	if out, err := exec.Command(RootlesskitBinary, "rm", "-rf", base).CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, out)
	}
}
