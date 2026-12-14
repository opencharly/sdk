package loaderkit

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/deploykit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
	"go.yaml.in/yaml/v4"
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

// A save of the per-host document writes what its read returned, so the read must not return the
// deployments an `import:` mounts.
func TestLoadDeployConfigViaExecutorSavesOwnDeploymentsOnly(t *testing.T) {
	// The fake walk yields one cache key for any document, so the materialize cache would
	// answer with another test's tree.
	cached := materializedTreeCacheEnabled
	materializedTreeCacheEnabled = false
	t.Cleanup(func() { materializedTreeCacheEnabled = cached })
	dir := t.TempDir()
	t.Setenv(SystemConfigEnv, filepath.Join(t.TempDir(), "absent.yml"))
	path := filepath.Join(dir, spec.UnifiedFileName)
	t.Setenv(spec.DeployConfigEnv, path)
	if err := os.WriteFile(path, []byte("import:\n- other: ./other.yml\nmine:\n  pod: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex := sdk.NewInProcExecutor(configProjectionClient{materialized: &spec.UnifiedFile{
		Deploy: map[string]spec.DeployNode{"mine": {Target: "pod", Image: "b"}},
		Namespaces: map[string]*spec.UnifiedFile{
			"other": {Deploy: map[string]spec.DeployNode{"check-theirs": {Target: "pod", Image: "b"}}},
		},
	}})
	ctx := context.Background()
	load := func() (*deploykit.DeployConfig, error) { return LoadDeployConfigViaExecutor(ctx, ex, dir) }
	dc, err := load()
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(string, *deploykit.DeployNode) (*yaml.Node, error) {
		return &yaml.Node{Kind: yaml.MappingNode}, nil
	}
	if err := deploykit.SaveDeployConfig(dc, marshal, load, ctx); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := yaml.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if got, want := slices.Sorted(maps.Keys(saved)), []string{"import", "mine"}; !slices.Equal(got, want) {
		t.Fatalf("saved top-level keys = %v, want %v:\n%s", got, want, data)
	}
}
