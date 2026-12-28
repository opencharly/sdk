package sdk

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

type callHeaderCaptureClient struct {
	pb.CharlyClient
	get, put, commit []byte
}

func (c *callHeaderCaptureClient) Get(_ context.Context, in *pb.GetInput, _ ...grpc.CallOption) (*pb.GetOutput, error) {
	c.get = append([]byte(nil), in.GetHeaderJson()...)
	return &pb.GetOutput{Get: []byte(`{"config":{}}`)}, nil
}

func (c *callHeaderCaptureClient) Put(_ context.Context, in *pb.PutInput, _ ...grpc.CallOption) (*pb.PutOutput, error) {
	c.put = append([]byte(nil), in.GetHeaderJson()...)
	return &pb.PutOutput{Put: []byte(`{"digest":"sha256:0000000000000000000000000000000000000000000000000000000000000000"}`)}, nil
}

func (c *callHeaderCaptureClient) Commit(_ context.Context, in *pb.CommitInput, _ ...grpc.CallOption) (*pb.CommitOutput, error) {
	c.commit = append([]byte(nil), in.GetHeaderJson()...)
	return &pb.CommitOutput{}, nil
}

func TestContextWithCallHeaderThreadsToStoreRows(t *testing.T) {
	client := &callHeaderCaptureClient{}
	ex := NewInProcExecutor(client, "test")
	ctx := ContextWithCallHeader(context.Background(), []byte(`{"call_id":"call-store","key":"subcommand:check","project":"proj"}`))

	if _, err := ex.Get(ctx, spec.StoreKeyWire{Config: &struct{}{}}); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if _, err := ex.Put(ctx, spec.PutInputWire{State: &spec.Opaque{"phase": "ready"}, Key: spec.StateKey{Identity: "app", Name: "binding"}}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := ex.Commit(ctx, spec.CommitInput{Identity: "app", Revision: spec.Digest("sha256:0000000000000000000000000000000000000000000000000000000000000000")}); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	for name, raw := range map[string][]byte{"get": client.get, "put": client.put, "commit": client.commit} {
		var got spec.CallHeader
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s header_json = %q: %v", name, raw, err)
		}
		if string(got.CallID) != "call-store" || string(got.Key) != "subcommand:check" || string(got.Project) != "proj" {
			t.Errorf("%s header = %+v, want call_id call-store key subcommand:check project proj", name, got)
		}
	}
}

func TestContextWithCallHeaderWithoutCallIDThreadsNoExecHeader(t *testing.T) {
	client := &callHeaderCaptureClient{}
	ex := NewInProcExecutor(client, "test")
	ctx := ContextWithCallHeader(context.Background(), []byte(`{"key":"subcommand:check"}`))
	if _, ok := exec.CallHeaderFromContext(ctx); ok {
		t.Fatal("exec header was threaded without a call_id")
	}
	if _, err := ex.Get(ctx, spec.StoreKeyWire{Config: &struct{}{}}); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(client.get) != 0 {
		t.Fatalf("Get header_json = %q, want empty without a call_id", client.get)
	}
}
