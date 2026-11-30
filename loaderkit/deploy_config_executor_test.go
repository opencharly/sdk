package loaderkit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// configProjectionClient supplies the registry-coupled loader legs while the
// real loader reads the per-host file and applies its projection contract.
type configProjectionClient struct {
	pb.ExecutorServiceClient
	materialized *spec.UnifiedFile
}

func (c configProjectionClient) HostBuild(_ context.Context, in *pb.HostBuildRequest, _ ...grpc.CallOption) (*pb.HostBuildReply, error) {
	var out []byte
	var err error
	switch in.GetKind() {
	case "loader-bootstrap":
		out = in.GetSpecJson()
	case "loader-walk", "loader-threaded":
		out = []byte(`{}`)
	case "loader-materialize":
		out, err = MarshalMaterialized(c.materialized)
	default:
		return nil, fmt.Errorf("unexpected host build: %s", in.GetKind())
	}
	return &pb.HostBuildReply{ResultJson: out}, err
}

func TestLoadDeployConfigViaExecutorCacheOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(SystemConfigEnv, filepath.Join(t.TempDir(), "absent.yml"))
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte("cache:\n  git: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex := sdk.NewInProcExecutor(configProjectionClient{materialized: &spec.UnifiedFile{}})
	dc, err := LoadDeployConfigViaExecutor(context.Background(), ex, dir)
	if err != nil {
		t.Fatalf("load cache-only overlay: %v", err)
	}
	if dc == nil {
		t.Fatal("valid cache-only overlay returned nil; want an empty deploy config")
	}
}
