package sdk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// stepTestClient is a pb.CharlyClient double for the `step` row alone: the embedded nil interface
// makes any other RPC panic loudly.
type stepTestClient struct {
	pb.CharlyClient
	step func(*pb.StepInput) (*pb.StepOutput, error)
}

func (c stepTestClient) Step(_ context.Context, in *pb.StepInput, _ ...grpc.CallOption) (*pb.StepOutput, error) {
	return c.step(in)
}

// TestStepRelaysNodeAndStepsAndDecodesVerdicts proves the executor sends DESIGN's #StepInput —
// the node and the authored steps, and no venue or phase — under the `host:step` call header, and
// returns the decoded #StepOutput verdicts in request order (D-PROTO-15).
func TestStepRelaysNodeAndStepsAndDecodesVerdicts(t *testing.T) {
	var gotKey string
	var gotRaw []byte
	client := stepTestClient{step: func(in *pb.StepInput) (*pb.StepOutput, error) {
		gotKey = relayKeyOf(t, in.GetHeaderJson())
		gotRaw = in.GetStep()
		return &pb.StepOutput{Step: []byte(`{"result":[{"step":1,"outcome":"passed","observed":{"exit_status":0,"stdout":"ok"}},{"step":2,"outcome":"failed","message":"exit status 1"}]}`)}, nil
	}}
	out, err := NewInProcExecutor(client, "test").Step(relayTestCtx(), spec.StepInput{
		Node: "web",
		Step: []spec.Step{{Check: "probe", Command: "true"}, {Check: "second", Command: "false"}},
	})
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if gotKey != "host:step" {
		t.Fatalf("call-header key = %q, want host:step", gotKey)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(gotRaw, &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent["node"] == nil || sent["step"] == nil {
		t.Fatalf("#StepInput payload = %s, want exactly node and step", gotRaw)
	}
	if len(out.Result) != 2 || out.Result[0].Step != 1 || out.Result[0].Outcome != "passed" || out.Result[0].Observed.Stdout != "ok" ||
		out.Result[1].Step != 2 || out.Result[1].Outcome != "failed" || out.Result[1].Message != "exit status 1" {
		t.Fatalf("decoded #StepOutput = %+v, want the two verdicts in request order", out)
	}
}

// TestStepSurfacesHostDenialAndRefusesEmptyReply proves a denied step reply is surfaced as the row
// error and an absent #StepOutput is a protocol error, never a pass with no verdicts.
func TestStepSurfacesHostDenialAndRefusesEmptyReply(t *testing.T) {
	denied := stepTestClient{step: func(*pb.StepInput) (*pb.StepOutput, error) {
		return nil, callerror.Errorf("invalid", "host:step is only for the run of a subcommand")
	}}
	in := spec.StepInput{Node: "web", Step: []spec.Step{{Check: "probe", Command: "true"}}}
	if _, err := NewInProcExecutor(denied, "test").Step(relayTestCtx(), in); err == nil || !strings.Contains(err.Error(), "invalid") || !strings.Contains(err.Error(), "only for the run") {
		t.Fatalf("Step denial error = %v, want the host's denied row error surfaced", err)
	}
	empty := stepTestClient{step: func(*pb.StepInput) (*pb.StepOutput, error) { return &pb.StepOutput{}, nil }}
	if _, err := NewInProcExecutor(empty, "test").Step(relayTestCtx(), in); err == nil || !strings.Contains(err.Error(), "empty #StepOutput") {
		t.Fatalf("empty reply error = %v, want a protocol error naming the empty #StepOutput", err)
	}
}
