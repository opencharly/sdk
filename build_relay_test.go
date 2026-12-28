package sdk

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// buildTestClient is a pb.CharlyClient double for the `build` row alone: the embedded nil interface
// makes any other RPC panic loudly.
type buildTestClient struct {
	pb.CharlyClient
	build func(*pb.BuildInput) (*pb.BuildOutput, error)
}

func (c buildTestClient) Build(_ context.Context, in *pb.BuildInput, _ ...grpc.CallOption) (*pb.BuildOutput, error) {
	return c.build(in)
}

const buildTestDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// TestBuildSendsTheCallerRequestAndDecodesTheArtifact proves the executor starts a build with
// DESIGN's #BuildRequest, the node and the form and nothing core derives, under the call header of
// the key it names, and returns the artifact of the form it asked for (D-ROLE-7).
func TestBuildSendsTheCallerRequestAndDecodesTheArtifact(t *testing.T) {
	var gotKey string
	var gotRaw []byte
	client := buildTestClient{build: func(in *pb.BuildInput) (*pb.BuildOutput, error) {
		gotKey = relayKeyOf(t, in.GetHeaderJson())
		gotRaw = in.GetBuild()
		return &pb.BuildOutput{Build: []byte(`{"artifact":{"form":"image","digest":"` + buildTestDigest + `"}}`)}, nil
	}}
	out, err := NewInProcExecutor(client, "test").Build(relayTestCtx(), "kind:pod", spec.BuildRequest{Identity: "web", Form: "image"})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if gotKey != "kind:pod" {
		t.Fatalf("call-header key = %q, want kind:pod", gotKey)
	}
	var sent map[string]any
	if err := json.Unmarshal(gotRaw, &sent); err != nil {
		t.Fatalf("the request is not JSON: %v", err)
	}
	if len(sent) != 2 || sent["identity"] != "web" || sent["form"] != "image" {
		t.Fatalf("the request is %v, want exactly the node and the form of #BuildRequest", sent)
	}
	if out.Artifact.Form != "image" || string(out.Artifact.Digest) != buildTestDigest {
		t.Fatalf("decoded artifact = %+v", out.Artifact)
	}
}

// TestBuildRefusesWhatIsNotTheBuildReplyAsked proves the executor refuses, rather than returns, a
// reply that is not the `build` reply for the form it asked for, and surfaces core's own answer.
func TestBuildRefusesWhatIsNotTheBuildReplyAsked(t *testing.T) {
	cases := []struct {
		name string
		out  *pb.BuildOutput
		err  error
		want string
	}{
		{"no payload", &pb.BuildOutput{}, nil, "no artifact"},
		{"another form", &pb.BuildOutput{Build: []byte(`{"artifact":{"form":"disk","digest":"` + buildTestDigest + `"}}`)}, nil, `not the "image" asked for`},
		{"not a digest", &pb.BuildOutput{Build: []byte(`{"artifact":{"form":"image","digest":"latest"}}`)}, nil, "is not a #Digest"},
		{"not json", &pb.BuildOutput{Build: []byte(`not json`)}, nil, "decode reply"},
		{"core refuses", nil, callerror.Errorf("not_found", "the identity is not a node of the project"), "not_found: the identity is not a node of the project"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := buildTestClient{build: func(*pb.BuildInput) (*pb.BuildOutput, error) { return tc.out, tc.err }}
			_, err := NewInProcExecutor(client, "test").Build(relayTestCtx(), "kind:pod", spec.BuildRequest{Identity: "web", Form: "image"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Build error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// TestBuildRefusesAnInvalidRequestBeforeSendingIt proves a registry key or a path is never sent as
// the node identity and a form that is not a #Word never crosses the wire.
func TestBuildRefusesAnInvalidRequestBeforeSendingIt(t *testing.T) {
	client := buildTestClient{build: func(*pb.BuildInput) (*pb.BuildOutput, error) {
		t.Fatal("an invalid request reached the wire")
		return nil, nil
	}}
	exec := NewInProcExecutor(client, "test")
	for _, in := range []spec.BuildRequest{
		{Identity: "kind:local", Form: "image"},
		{Identity: "/tmp/derived-view", Form: "image"},
		{Identity: "web", Form: ""},
		{Identity: "web", Form: "Image"},
	} {
		if _, err := exec.Build(relayTestCtx(), "kind:pod", in); err == nil {
			t.Fatalf("Build(%+v) was accepted", in)
		}
	}
}

// TestBuildRefusesAKeyThatIsNotTheNodesKind proves the call-header key is the key of the node's
// kind: a driver key, a bare word and the identity are refused before they reach the wire.
func TestBuildRefusesAKeyThatIsNotTheNodesKind(t *testing.T) {
	client := buildTestClient{build: func(*pb.BuildInput) (*pb.BuildOutput, error) {
		t.Fatal("a request under a key that is not a kind key reached the wire")
		return nil, nil
	}}
	exec := NewInProcExecutor(client, "test")
	for _, key := range []string{"driver:pod", "pod", "web", "kind:", "kind:Pod", ""} {
		if _, err := exec.Build(relayTestCtx(), key, spec.BuildRequest{Identity: "web", Form: "image"}); err == nil {
			t.Fatalf("Build under key %q was accepted", key)
		}
	}
}

// TestNoCallSendsABuildInput proves a plain request for `build` cannot be sent: no exported method
// of the executor takes the #BuildInput core derives for the kind's owner (D-ROLE-7).
func TestNoCallSendsABuildInput(t *testing.T) {
	typ := reflect.TypeOf(&Executor{})
	input := reflect.TypeOf(spec.BuildInput{})
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		for j := 0; j < m.Type.NumIn(); j++ {
			if m.Type.In(j) == input {
				t.Fatalf("Executor.%s takes a spec.BuildInput: a plain request for build could be sent", m.Name)
			}
		}
	}
}
