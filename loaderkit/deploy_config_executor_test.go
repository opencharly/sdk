package loaderkit

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/deploykit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc"
)

// configProjectionClient answers the `project` host row with the test's materialized
// project while the real loader reads the per-host file and applies its projection contract.
type configProjectionClient struct {
	pb.CharlyClient
	materialized *spec.UnifiedFile
}

func (c configProjectionClient) Project(_ context.Context, _ *pb.ProjectInput, _ ...grpc.CallOption) (*pb.ProjectOutput, error) {
	raw, err := MarshalMaterialized(c.materialized)
	if err != nil {
		return nil, err
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	out, err := json.Marshal(spec.Resolved{Value: v})
	if err != nil {
		return nil, err
	}
	return &pb.ProjectOutput{Project: out}, nil
}

func TestLoadDeployConfigViaExecutorCacheOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(SystemConfigEnv, filepath.Join(t.TempDir(), "absent.yml"))
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte("cache:\n  git: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex := sdk.NewInProcExecutor(configProjectionClient{materialized: &spec.UnifiedFile{}}, "test")
	dc, err := LoadDeployConfigViaExecutor(sdk.ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`)), ex, dir)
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
	}}, "test")
	ctx := sdk.ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`))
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
