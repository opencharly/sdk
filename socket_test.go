package sdk

import (
	"context"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// hostStub answers the host `get` row with a config section, proving the executor reaches the
// service core serves on the descriptor CHARLY_HOST_SOCKET numbers.
type hostStub struct{ pb.UnimplementedCharlyServer }

func (hostStub) Get(context.Context, *pb.GetInput) (*pb.GetOutput, error) {
	return &pb.GetOutput{Get: []byte(`{"config":{"tenant":"demo"}}`)}, nil
}

// descriptorChildEnv marks the test binary as the plugin child of TestExecutorForInvokeDialsHostDescriptor.
const descriptorChildEnv = "SDK_DESCRIPTOR_CHILD"

// oneConnListener hands one already-connected socket to a gRPC server, as core does with the
// descriptor it inherits to a plugin.
type oneConnListener struct {
	ch   chan net.Conn
	once sync.Once
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	c, ok := <-l.ch
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}

func (l *oneConnListener) Close() error {
	l.once.Do(func() { close(l.ch) })
	return nil
}

func (l *oneConnListener) Addr() net.Addr { return &net.UnixAddr{Name: "descriptor", Net: "unix"} }

// TestExecutorForInvokeDialsHostDescriptor proves D-PROTO-2 for the plugin side: the executor
// reaches the host through the descriptor core inherits to the plugin, never a path. The process
// holds one host client for its lifetime, so the test re-runs the test binary as the plugin child
// with one end of a socketpair as descriptor 3 and CHARLY_HOST_SOCKET=3, an otherwise empty
// environment, and serves the host stub on the other end here.
func TestExecutorForInvokeDialsHostDescriptor(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	coreEnd, childEnd := os.NewFile(uintptr(fds[0]), "core"), os.NewFile(uintptr(fds[1]), "plugin")
	t.Cleanup(func() { _ = childEnd.Close() })
	conn, err := net.FileConn(coreEnd)
	_ = coreEnd.Close()
	if err != nil {
		t.Fatalf("connect the core end: %v", err)
	}
	lis := &oneConnListener{ch: make(chan net.Conn, 1)}
	lis.ch <- conn
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, hostStub{})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	// Cleanups run last-first: closing the core end first ends a handshake a child that never
	// connected leaves open, which Stop would otherwise wait out.
	t.Cleanup(func() { _ = conn.Close() })

	cmd := exec.Command(os.Args[0], "-test.run=^TestDescriptorChild$", "-test.v")
	cmd.Env = []string{descriptorChildEnv + "=1", transport.HostSocketEnv + "=3"}
	cmd.ExtraFiles = []*os.File{childEnd}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the plugin child failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "tenant=demo") {
		t.Fatalf("the child did not read the host's config through the descriptor:\n%s", out)
	}
}

// TestDescriptorChild is the plugin side of TestExecutorForInvokeDialsHostDescriptor: it runs only
// in the child process the parent test starts.
func TestDescriptorChild(t *testing.T) {
	if os.Getenv(descriptorChildEnv) != "1" {
		t.Skip("runs only as the child of TestExecutorForInvokeDialsHostDescriptor")
	}
	ex, err := ExecutorForInvoke(context.Background(), "demo")
	if err != nil {
		t.Fatalf("ExecutorForInvoke: %v", err)
	}
	out, err := ex.Get(context.Background(), spec.StoreKeyWire{Config: &struct{}{}})
	if err != nil {
		t.Fatalf("get through the host descriptor: %v", err)
	}
	if out.Config == nil || (*out.Config)["tenant"] != "demo" {
		t.Fatalf("host config = %#v, want tenant demo", out.Config)
	}
	t.Logf("tenant=%s", (*out.Config)["tenant"])
}

func TestExecutorForInvokePrefersContextExecutor(t *testing.T) {
	t.Setenv(transport.HostSocketEnv, "")
	want := NewInProcExecutor(nil, "demo")
	ctx := ContextWithExecutor(context.Background(), want)
	got, err := ExecutorForInvoke(ctx, "demo")
	if err != nil {
		t.Fatalf("ExecutorForInvoke(ctx): %v", err)
	}
	if got != want {
		t.Fatal("ExecutorForInvoke did not return the context executor")
	}
	if _, err := ExecutorForInvoke(context.Background(), "demo"); err == nil {
		t.Fatal("ExecutorForInvoke without a context executor or host descriptor returned no error")
	}
}

func TestServeModeUsesPluginSocketEnv(t *testing.T) {
	t.Setenv(transport.PluginSocketEnv, "3")
	if !IsServeMode() {
		t.Fatal("IsServeMode = false with CHARLY_PLUGIN_SOCKET set")
	}
	t.Setenv(transport.PluginSocketEnv, "")
	if IsServeMode() {
		t.Fatal("IsServeMode = true without CHARLY_PLUGIN_SOCKET")
	}
}
