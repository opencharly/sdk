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

// transitionTestClient is a pb.CharlyClient double for the `transition` row alone: the embedded nil
// interface makes any other RPC panic loudly.
type transitionTestClient struct {
	pb.CharlyClient
	transition func(*pb.TransitionInput) (*pb.TransitionOutput, error)
}

func (c transitionTestClient) Transition(_ context.Context, in *pb.TransitionInput, _ ...grpc.CallOption) (*pb.TransitionOutput, error) {
	return c.transition(in)
}

// TestTransitionSendsTheCallerRequest proves the executor starts a transition with DESIGN's
// #TransitionRequest, the node and the target state and nothing core derives, under the call header
// of the node's kind key, and returns once core answers #Done (D-ROLE-7).
func TestTransitionSendsTheCallerRequest(t *testing.T) {
	var gotKey string
	var gotRaw []byte
	client := transitionTestClient{transition: func(in *pb.TransitionInput) (*pb.TransitionOutput, error) {
		gotKey = relayKeyOf(t, in.GetHeaderJson())
		gotRaw = in.GetTransition()
		return &pb.TransitionOutput{Transition: []byte(`{}`)}, nil
	}}
	if err := NewInProcExecutor(client, "test").Transition(relayTestCtx(), "kind:local", spec.TransitionRequest{Identity: "bed", To: "running"}); err != nil {
		t.Fatalf("Transition: %v", err)
	}
	if gotKey != "kind:local" {
		t.Fatalf("call-header key = %q, want kind:local", gotKey)
	}
	var sent map[string]any
	if err := json.Unmarshal(gotRaw, &sent); err != nil {
		t.Fatalf("the request is not JSON: %v", err)
	}
	if len(sent) != 2 || sent["identity"] != "bed" || sent["to"] != "running" {
		t.Fatalf("the request is %v, want exactly the node and the target state of #TransitionRequest", sent)
	}
}

// TestTransitionRefusesWhatIsNotTheDoneReply proves the executor refuses, rather than accepts, a
// reply that is not #Done, and surfaces core's own answer by its code.
func TestTransitionRefusesWhatIsNotTheDoneReply(t *testing.T) {
	cases := []struct {
		name string
		out  *pb.TransitionOutput
		err  error
		want string
	}{
		{"no payload", &pb.TransitionOutput{}, nil, "no #Done"},
		{"a body", &pb.TransitionOutput{Transition: []byte(`{"state":"running"}`)}, nil, "not a #Done"},
		{"null", &pb.TransitionOutput{Transition: []byte(`null`)}, nil, "not a #Done"},
		{"not json", &pb.TransitionOutput{Transition: []byte(`done`)}, nil, "not a #Done"},
		{"two results", &pb.TransitionOutput{Transition: []byte(`{}{}`)}, nil, "more than one #Done"},
		{"core refuses", nil, callerror.Errorf("invalid", "the key is not the node's kind"), "invalid: the key is not the node's kind"},
		{"core finds the state invalid", nil, callerror.Errorf("invalid", "to: unknown state"), "invalid: to: unknown state"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := transitionTestClient{transition: func(*pb.TransitionInput) (*pb.TransitionOutput, error) { return tc.out, tc.err }}
			err := NewInProcExecutor(client, "test").Transition(relayTestCtx(), "kind:local", spec.TransitionRequest{Identity: "bed", To: "running"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Transition error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// TestTransitionRefusesAnInvalidRequestBeforeSendingIt proves a driver key, a bare word, a registry
// key or a path as the identity, and a state that is not a #Word never reach the wire: a caller never
// selects a driver, and core is never asked what the shape cannot hold.
func TestTransitionRefusesAnInvalidRequestBeforeSendingIt(t *testing.T) {
	client := transitionTestClient{transition: func(*pb.TransitionInput) (*pb.TransitionOutput, error) {
		t.Fatal("an invalid request reached the wire")
		return nil, nil
	}}
	exec := NewInProcExecutor(client, "test")
	for _, c := range []struct {
		key string
		in  spec.TransitionRequest
	}{
		{"driver:local", spec.TransitionRequest{Identity: "bed", To: "running"}},
		{"local", spec.TransitionRequest{Identity: "bed", To: "running"}},
		{"", spec.TransitionRequest{Identity: "bed", To: "running"}},
		{"kind:Local", spec.TransitionRequest{Identity: "bed", To: "running"}},
		{"kind:local", spec.TransitionRequest{Identity: "kind:local", To: "running"}},
		{"kind:local", spec.TransitionRequest{Identity: "/tmp/derived-view", To: "running"}},
		{"kind:local", spec.TransitionRequest{Identity: "bed", To: ""}},
		{"kind:local", spec.TransitionRequest{Identity: "bed", To: "Running"}},
	} {
		if err := exec.Transition(relayTestCtx(), c.key, c.in); err == nil {
			t.Fatalf("Transition(%q, %+v) was accepted", c.key, c.in)
		}
	}
}

// TestNoCallSendsATransitionInput proves a plain request for `transition` cannot be sent: no
// exported method of the executor takes the #TransitionInput core derives for the driver's owner.
func TestNoCallSendsATransitionInput(t *testing.T) {
	typ := reflect.TypeOf(&Executor{})
	input := reflect.TypeOf(spec.TransitionInput{})
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		for j := 0; j < m.Type.NumIn(); j++ {
			if m.Type.In(j) == input {
				t.Fatalf("Executor.%s takes a spec.TransitionInput: a plain request for transition could be sent", m.Name)
			}
		}
	}
}
