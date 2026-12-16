package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/schema"
	"github.com/opencharly/spec/schemaconcat"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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
		return nil, status.FromContextError(err).Err()
	}
	frame, err := stream.Recv()
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if errors.Is(err, io.EOF) {
		return nil, status.Error(codes.InvalidArgument, "terminal call: missing first frame")
	}
	if err != nil {
		return nil, err
	}
	if len(frame.GetHeaderJson()) == 0 || frame.GetCallId() == "" || len(frame.GetInputJson()) == 0 || len(frame.GetStreamJson()) != 0 || !json.Valid(frame.GetInputJson()) {
		return nil, status.Error(codes.InvalidArgument, "terminal call: first frame requires header, call ID and JSON input only")
	}
	header, err := decodeTerminalHeader(frame.GetHeaderJson())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "terminal call: %v", err)
	}
	if string(header.CallID) != frame.GetCallId() {
		return nil, status.Error(codes.InvalidArgument, "terminal call: first frame call ID does not match the header")
	}
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, status.Error(codes.Internal, "terminal call: encode validated header")
	}
	ctx = ContextWithCallHeader(ctx, raw)
	ctx = exec.ContextWithCallHeader(ctx, exec.CallHeader{
		CallID: string(header.CallID), Key: string(header.Key), Project: string(header.Project),
		Deadline: string(header.Deadline), Grace: string(header.Grace),
	})
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return &TerminalCall{stream: stream, ctx: ctx, header: header, input: append(json.RawMessage(nil), frame.GetInputJson()...)}, nil
}

// Recv accepts only continuation stream frames. The first frame binds the
// stream's identity; a continuation can omit the ID, as the Spec sender does,
// but an explicit ID cannot replace it.
func (c *TerminalCall) Recv() (*pb.TerminalFrame, error) {
	if err := c.ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	frame, err := c.stream.Recv()
	if ce := c.ctx.Err(); ce != nil {
		return nil, status.FromContextError(ce).Err()
	}
	if err != nil {
		return nil, err
	}
	if len(frame.GetHeaderJson()) != 0 || len(frame.GetInputJson()) != 0 || len(frame.GetStreamJson()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "terminal call: continuation must contain stream data and no header or input")
	}
	if got := frame.GetCallId(); got != "" && got != string(c.header.CallID) {
		return nil, status.Error(codes.InvalidArgument, "terminal call: continuation call ID does not match the header")
	}
	return frame, nil
}

var terminalHeaderSchema struct {
	once       sync.Once
	mu         sync.Mutex
	ctx        *cue.Context
	definition cue.Value
	err        error
}

// Read the signed schema before projecting defaults to Go. The ordinary
// Go-first decoder would materialize an omitted grace as an invalid empty value.
func decodeTerminalHeader(raw []byte) (spec.CallHeader, error) {
	if !json.Valid(raw) {
		return spec.CallHeader{}, errors.New("invalid call header JSON")
	}
	terminalHeaderSchema.once.Do(func() {
		source, _, err := schemaconcat.ConcatSchema(schema.FS, ".", nil)
		if err != nil {
			terminalHeaderSchema.err = err
			return
		}
		ctx := cuecontext.New()
		root := ctx.CompileString(source)
		if err := root.Err(); err != nil {
			terminalHeaderSchema.err = err
			return
		}
		terminalHeaderSchema.ctx = ctx
		terminalHeaderSchema.definition = root.LookupPath(cue.ParsePath("#CallHeader"))
		terminalHeaderSchema.err = terminalHeaderSchema.definition.Err()
	})
	if err := terminalHeaderSchema.err; err != nil {
		return spec.CallHeader{}, fmt.Errorf("read signed call header schema: %w", err)
	}
	terminalHeaderSchema.mu.Lock()
	defer terminalHeaderSchema.mu.Unlock()
	input := terminalHeaderSchema.ctx.CompileBytes(raw)
	v := terminalHeaderSchema.definition.Unify(input)
	if err := v.Validate(cue.Concrete(true)); err != nil {
		return spec.CallHeader{}, fmt.Errorf("invalid signed call header: %w", err)
	}
	var header spec.CallHeader
	if err := v.Decode(&header); err != nil {
		return spec.CallHeader{}, fmt.Errorf("decode signed call header: %w", err)
	}
	return header, nil
}
