package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// reportTestClient is a pb.CharlyClient double for the `report` row alone: any other RPC panics.
type reportTestClient struct {
	pb.CharlyClient
	report func(*pb.ReportInput) error
}

func (c reportTestClient) Report(_ context.Context, in *pb.ReportInput, _ ...grpc.CallOption) (*pb.ReportOutput, error) {
	return &pb.ReportOutput{}, c.report(in)
}

// TestReportSendsTheEventOfTheServedCall proves the executor sends the #Event under the `host:report` header, with
// the served call's id in place of whatever the caller wrote, and needs a served call to do it (D-PROTO-12).
func TestReportSendsTheEventOfTheServedCall(t *testing.T) {
	var sent spec.Event
	var key string
	executor := NewInProcExecutor(reportTestClient{report: func(in *pb.ReportInput) error {
		key = relayKeyOf(t, in.GetHeaderJson())
		return json.Unmarshal(in.GetReport(), &sent)
	}}, "test")
	err := executor.Report(relayTestCtx(), spec.Event{Call_id: "another", Identity: "app", Activity: "stop", Message: "ended by force"})
	if err != nil {
		t.Fatal(err)
	}
	if key != "host:report" || sent.Call_id != "test-call" || sent.Identity != "app" || sent.Activity != "stop" || sent.Message != "ended by force" {
		t.Fatalf("sent under %q: %+v", key, sent)
	}
	if err := executor.Report(context.Background(), spec.Event{Activity: "stop", Message: "x"}); err == nil {
		t.Error("a report outside a served call was sent")
	}
}

// TestReportSurfacesHostDenial proves a refusal of the row comes back as the #Error it ended with.
func TestReportSurfacesHostDenial(t *testing.T) {
	executor := NewInProcExecutor(reportTestClient{report: func(*pb.ReportInput) error {
		return callerror.Errorf("invalid", "no")
	}}, "test")
	err := executor.Report(relayTestCtx(), spec.Event{Activity: "stop", Message: "x"})
	var e *callerror.Error
	if !errors.As(err, &e) || e.Said.Code != "invalid" {
		t.Fatalf("err = %v", err)
	}
}
