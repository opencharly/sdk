package sdk

import (
	"context"
	"encoding/json"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Report sends core one event of the call being served (D-PROTO-10): progress, or a notice the person who runs the
// command should read, which core writes to the invocation log. The call id is the served call's, whatever the
// event holds.
func (e *Executor) Report(ctx context.Context, event spec.Event) error {
	hdr, err := relayHeader(ctx, "host:report")
	if err != nil {
		return err
	}
	header, _ := CallHeaderFromContext(ctx)
	event.Call_id = header.CallID
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = e.client.Report(ctx, &pb.ReportInput{Report: payload, HeaderJson: hdr})
	return rowError("report", "host:report", err)
}
