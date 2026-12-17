package sdk

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// hostStub answers the host `get` row with a config section, proving the executor dials the
// service core serves at CHARLY_HOST_SOCKET.
type hostStub struct{ pb.UnimplementedCharlyServer }

func (hostStub) Get(context.Context, *pb.GetInput) (*pb.GetOutput, error) {
	return &pb.GetOutput{Get: []byte(`{"config":{"tenant":"demo"}}`)}, nil
}

func TestExecutorForInvokeDialsHostSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.sock")
	lis, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, hostStub{})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	t.Setenv(transport.HostSocketEnv, path)

	ex, err := ExecutorForInvoke(context.Background(), "demo")
	if err != nil {
		t.Fatalf("ExecutorForInvoke: %v", err)
	}
	out, err := ex.Get(context.Background(), spec.StoreKeyWire{Config: &struct{}{}})
	if err != nil {
		t.Fatalf("get through the host socket: %v", err)
	}
	if out.Config == nil || (*out.Config)["tenant"] != "demo" {
		t.Fatalf("host config = %#v, want tenant demo", out.Config)
	}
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
		t.Fatal("ExecutorForInvoke without a context executor or host socket returned no error")
	}
}

func TestServeModeUsesPluginSocketEnv(t *testing.T) {
	t.Setenv(transport.PluginSocketEnv, "/tmp/plugin.sock")
	if !IsServeMode() {
		t.Fatal("IsServeMode = false with CHARLY_PLUGIN_SOCKET set")
	}
	t.Setenv(transport.PluginSocketEnv, "")
	if IsServeMode() {
		t.Fatal("IsServeMode = true without CHARLY_PLUGIN_SOCKET")
	}
}
