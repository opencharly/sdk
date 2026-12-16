package deploykit

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// TestRenderGeneratorCarriesAuthoredNodeInput proves a known render caller relays DESIGN's
// #NodeInput: the payload carries the authored node identity and the caller's linked reference
// map, never the registry key kind:egress.
func TestRenderGeneratorCarriesAuthoredNodeInput(t *testing.T) {
	ctx := sdk.ContextWithCallHeader(context.Background(), []byte(`{"call_id":"test-call","key":"test","deadline":"1m","grace":"10s"}`))
	refs := map[string]spec.Resolved{
		"db": {Kind: "pod", Digest: spec.Digest("sha256:" + strings.Repeat("d", 64)), Value: spec.Opaque{"image": "postgres"}},
	}
	var got spec.NodeInput
	client := stubExecutorClient{validate: func(in *pb.ValidateInput) (*pb.ValidateOutput, error) {
		if key := relayKey(t, in.GetHeaderJson()); key != "kind:egress" {
			t.Fatalf("validate call-header key = %q, want kind:egress", key)
		}
		if err := json.Unmarshal(in.GetValidate(), &got); err != nil {
			t.Fatal(err)
		}
		return &pb.ValidateOutput{Validate: []byte(`{"diagnostic":[]}`)}, nil
	}}
	ex := sdk.NewInProcExecutor(client, "test")
	g, err := NewRenderGeneratorFromProject(ctx, ex, &spec.ResolvedProject{}, t.TempDir(), false, nil, "render-node", refs)
	if err != nil {
		t.Fatalf("NewRenderGeneratorFromProject: %v", err)
	}
	if err := g.ValidateEgress("traefik_routes", "demo", []byte("x")); err != nil {
		t.Fatalf("ValidateEgress: %v", err)
	}
	if got.Identity != "render-node" {
		t.Fatalf("validate identity = %q, want authored render-node", got.Identity)
	}
	if len(got.Reference) != 1 || got.Reference["db"].Kind != "pod" || got.Reference["db"].Value["image"] != "postgres" {
		t.Fatalf("validate reference = %+v, want the caller's resolved linked references", got.Reference)
	}
}
