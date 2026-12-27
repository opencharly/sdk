package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

type terminalReceiver interface {
	Context() context.Context
	Recv() (*pb.TerminalFrame, error)
}

// TerminalCall is a validated inbound Run or Exec request. The transport still
// owns caller identity and authorization; a header alone does not grant access.
type TerminalCall struct {
	stream terminalReceiver
	ctx    context.Context
	header spec.CallHeader
	input  json.RawMessage
}

// Context carries the validated header to the SDK relay and Spec exec sender.
func (c *TerminalCall) Context() context.Context { return c.ctx }

// Header is the typed header sent with the first request frame.
func (c *TerminalCall) Header() spec.CallHeader { return c.header }

// Input returns the row's original JSON without reinterpreting its domain type.
func (c *TerminalCall) Input() json.RawMessage { return append(json.RawMessage(nil), c.input...) }

// ReceiveTerminalCall consumes and validates the first request from either
// generated terminal row. Use the returned call's Recv for later stream frames.
func ReceiveTerminalCall(stream terminalReceiver) (*TerminalCall, error) {
	ctx := stream.Context()
	if err := ctx.Err(); err != nil {
		return nil, callerror.Answer(err)
	}
	frame, err := stream.Recv()
	if err := ctx.Err(); err != nil {
		return nil, callerror.Answer(err)
	}
	if errors.Is(err, io.EOF) {
		return nil, callerror.Errorf("invalid", "terminal call: missing first frame")
	}
	if err != nil {
		return nil, err
	}
	if len(frame.GetHeaderJson()) == 0 || frame.GetCallId() == "" || len(frame.GetInputJson()) == 0 || len(frame.GetStreamJson()) != 0 || !json.Valid(frame.GetInputJson()) {
		return nil, callerror.Errorf("invalid", "terminal call: first frame requires header, call ID and JSON input only")
	}
	var header spec.CallHeader
	if err := climodel.DecodeReceivedJSON("#CallHeader", frame.GetHeaderJson(), &header); err != nil {
		return nil, callerror.Errorf("invalid", "terminal call: %v", err)
	}
	if string(header.CallID) != frame.GetCallId() {
		return nil, callerror.Errorf("invalid", "terminal call: first frame call ID does not match the header")
	}
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, callerror.Errorf("internal", "terminal call: encode validated header")
	}
	ctx = ContextWithCallHeader(ctx, raw)
	if err := ctx.Err(); err != nil {
		return nil, callerror.Answer(err)
	}
	return &TerminalCall{stream: stream, ctx: ctx, header: header, input: append(json.RawMessage(nil), frame.GetInputJson()...)}, nil
}

// Recv accepts only continuation stream frames. The first frame binds the
// stream's identity; a continuation can omit the ID, as the Spec sender does,
// but an explicit ID cannot replace it.
func (c *TerminalCall) Recv() (*pb.TerminalFrame, error) {
	if err := c.ctx.Err(); err != nil {
		return nil, callerror.Answer(err)
	}
	frame, err := c.stream.Recv()
	if ce := c.ctx.Err(); ce != nil {
		return nil, callerror.Answer(ce)
	}
	if err != nil {
		return nil, err
	}
	if len(frame.GetHeaderJson()) != 0 || len(frame.GetInputJson()) != 0 || len(frame.GetStreamJson()) == 0 {
		return nil, callerror.Errorf("invalid", "terminal call: continuation must contain stream data and no header or input")
	}
	if got := frame.GetCallId(); got != "" && got != string(c.header.CallID) {
		return nil, callerror.Errorf("invalid", "terminal call: continuation call ID does not match the header")
	}
	return frame, nil
}
