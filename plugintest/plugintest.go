// Package plugintest starts a plugin the way core does, so that a plugin's own tests reach it as a
// process and not as a Go value.
package plugintest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/transport"
)

// Start builds the command in the package directory pkg, runs `<binary> serve` with an environment
// that holds the two socket variables and nothing else (D-PROTO-2), and returns the client of its
// Charly service. host answers the requests the plugin sends core; nil refuses each of them. The
// process ends with the test, which fails when it does not end by itself after `shutdown`.
func Start(t testing.TB, pkg string, host pb.CharlyServer) pb.CharlyClient {
	t.Helper()
	recordPluginFiles(t, pkg)
	bin := filepath.Join(t.TempDir(), "plugin")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, pkg).CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, out)
	}
	if host == nil {
		host = pb.UnimplementedCharlyServer{}
	}
	ours, theirs := pair(t, "plugin")
	hostOurs, hostTheirs := pair(t, "host")

	cmd := exec.Command(bin, "serve")
	cmd.Env = []string{transport.PluginSocketEnv + "=3", transport.HostSocketEnv + "=4"}
	cmd.ExtraFiles = []*os.File{theirs, hostTheirs}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the plugin: %v", err)
	}
	closeFile(t, theirs)
	closeFile(t, hostTheirs)

	hostConn := conn(t, hostOurs)
	served := make(chan error, 1)
	go func() {
		served <- transport.ServeConn(hostConn, func(s *grpc.Server) { pb.RegisterCharlyServer(s, host) })
	}()
	plugin, err := transport.Connect(conn(t, ours))
	if err != nil {
		t.Fatalf("connect to the plugin: %v", err)
	}
	t.Cleanup(func() {
		if _, err := plugin.Charly.Shutdown(context.Background(), &pb.Empty{}); err != nil {
			t.Errorf("shutdown: %v", err)
		}
		if err := plugin.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Errorf("the plugin ended with %v", err)
		}
		if err := <-served; err != nil {
			t.Errorf("the host service ended with %v", err)
		}
	})
	return plugin.Charly
}

// recordPluginFiles opens every file of the plugin that its build reads: the source and embedded
// files of the packages the command is built from, and the go.mod of its module. The build is a
// process of its own and the test never imports the plugin, so the go command sees no change when
// the plugin's code changes and reuses the pass it cached. A file the test opens is a file the go
// command watches, so the test runs again when one of them changes.
func recordPluginFiles(t testing.TB, pkg string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", "-json", pkg).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("go list -deps %s: %v\n%s", pkg, err, exit.Stderr)
		}
		t.Fatalf("go list -deps %s: %v", pkg, err)
	}
	type listed struct {
		ImportPath string
		Dir        string
		GoFiles    []string
		CgoFiles   []string
		CFiles     []string
		CXXFiles   []string
		MFiles     []string
		HFiles     []string
		FFiles     []string
		SFiles     []string
		EmbedFiles []string
		Module     *struct{ Dir string }
	}
	var pkgs []listed
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listed
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("go list -deps %s: %v", pkg, err)
		}
		pkgs = append(pkgs, p)
	}
	// go list visits the named packages last. Its package is the plugin's: the packages of its module
	// are the plugin's own, or, when pkg names a file instead of a package (`./cmd/serve/main.go`),
	// the packages `command-line-arguments` names.
	last := pkgs[len(pkgs)-1]
	paths := map[string]bool{}
	add := func(p listed) {
		for _, names := range [][]string{p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles, p.EmbedFiles} {
			for _, name := range names {
				paths[filepath.Join(p.Dir, name)] = true
			}
		}
	}
	for _, p := range pkgs {
		if last.Module != nil {
			if p.Module != nil && p.Module.Dir == last.Module.Dir {
				add(p)
			}
		} else if p.ImportPath == last.ImportPath {
			add(p)
		}
	}
	if last.Module != nil {
		paths[filepath.Join(last.Module.Dir, "go.mod")] = true
	}
	for path := range paths {
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("record the plugin's file %s: %v", path, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", path, err)
		}
	}
}

func pair(t testing.TB, name string) (ours, theirs *os.File) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("socket pair: %v", err)
	}
	return os.NewFile(uintptr(fds[0]), name), os.NewFile(uintptr(fds[1]), name)
}

func conn(t testing.TB, f *os.File) net.Conn {
	t.Helper()
	c, err := net.FileConn(f)
	if err != nil {
		t.Fatalf("socket: %v", err)
	}
	closeFile(t, f)
	return c
}

func closeFile(t testing.TB, f *os.File) {
	t.Helper()
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}
