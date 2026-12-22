// Package plugintest starts a plugin the way core does, so that a plugin's own tests reach it as a
// process and not as a Go value.
package plugintest

import (
	"context"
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
