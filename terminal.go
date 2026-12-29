package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// Terminal is one end of a call that streams both ways (D-PROTO-10): what comes in, what goes out, and the size
// of the window. Input ends with io.EOF only when all of it has arrived; any other error says that it is not
// whole. Resize gives each new size, of several unread ones the last, and is closed with the input. A caller
// may leave any of them nil.
type Terminal struct {
	Input  io.Reader
	Output io.Writer
	Resize <-chan spec.StreamResize
}

// errCallOver answers whatever still reads or writes after its method returned.
var errCallOver = errors.New("the call is over")

// received gives the input of a served call as it comes. end stops it, and what still reads gets errCallOver. announced is
// for a call that has a terminal only when its first message is a size (D-PROTO-26): resize is closed at any other.
func (c *TerminalCall) received(announced bool) (in io.Reader, resize <-chan spec.StreamResize, end func()) {
	from, to := io.Pipe()
	sizes := make(chan spec.StreamResize, 1)
	go func() {
		none := sync.OnceFunc(func() { close(sizes) })
		defer none()
		_ = to.CloseWithError(c.pump(to, sizes, announced, none)) // it never fails
	}()
	return from, sizes, func() { _ = to.CloseWithError(errCallOver) } // it never fails, and an end that came first stays
}

func (c *TerminalCall) pump(to io.Writer, sizes chan spec.StreamResize, announced bool, none func()) error {
	window := !announced
	for first := true; ; first = false {
		frame, err := c.Recv()
		if err != nil {
			return err // io.EOF at the end of the input
		}
		arm, err := readArm(frame)
		if err != nil {
			return err
		}
		if first && arm.Resize != nil {
			window = true
		} else if !window {
			none()
		}
		switch {
		case arm.Resize != nil && !window:
			return callerror.Errorf("invalid", "a size comes first or not at all")
		case arm.Resize != nil:
			select { // only the last size counts
			case <-sizes:
			default:
			}
			sizes <- *arm.Resize
		case arm.Chunk != nil && arm.Chunk.Stream == "stdin":
			data, err := base64.StdEncoding.DecodeString(string(arm.Chunk.Data))
			if err != nil {
				return callerror.Errorf("invalid", "a chunk of the input: %v", err)
			}
			if len(data) == 0 { // a reader would have to take it before anything else comes
				continue
			}
			if _, err := to.Write(data); err != nil {
				return err
			}
		default:
			return callerror.Errorf("invalid", "a caller sends chunks of stdin and sizes only")
		}
	}
}

// readArm reads the one arm of #Stream a frame carries (D-PROTO-6).
func readArm(frame *pb.TerminalFrame) (spec.StreamWire, error) {
	var arm spec.StreamWire
	if err := climodel.DecodeReceivedJSON("#Stream", frame.GetStreamJson(), &arm); err != nil {
		return arm, callerror.Errorf("invalid", "%v", err)
	}
	return arm, nil
}

// Copy asks core for the files of a deployment (D-VENUE-1, D-VENUE-6): with `into` it sends the tar archive
// t.Input, with `from` it writes one to t.Output. An archive is whole only when Copy returns no error. key is
// the key of the node's kind (`kind:pod`), never a driver's.
func (e *Executor) Copy(ctx context.Context, key string, in spec.CopyRequest, t Terminal) error {
	return converse(ctx, "copy", key, "#CopyRequest", in, t, e.client.Copy)
}

// Console holds a terminal on the console of a deployment until the console or ctx ends (D-VENUE-5, D-VENUE-6).
// The deployment runs on.
func (e *Executor) Console(ctx context.Context, key string, in spec.NodeRequest, t Terminal) error {
	return converse(ctx, "console", key, "#NodeRequest", in, t, e.client.Console)
}

// converse sends the caller request `in`, then the input of t, and writes what comes back. When it returns, a
// read of t.Input may still be under way: only its owner can end that.
func converse[S grpc.BidiStreamingClient[pb.TerminalFrame, pb.TerminalFrame]](ctx context.Context, method, key, takes string, in any, t Terminal, open func(context.Context, ...grpc.CallOption) (S, error)) error {
	if err := validateKindKey(method, key); err != nil {
		return err
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("sdk: %s %s: marshal request: %w", method, key, err)
	}
	var held any
	if err := climodel.DecodeReceivedJSON(takes, payload, &held); err != nil {
		return fmt.Errorf("sdk: %s %s: %w", method, key, err)
	}
	header, err := relayHeader(ctx, key)
	if err != nil {
		return err
	}
	call, _ := CallHeaderFromContext(ctx) // relayHeader read it
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	stream, err := open(ctx)
	if err != nil {
		return rowError(method, key, err)
	}
	// A send fails only when the call is over, and Recv says why.
	if stream.Send(&pb.TerminalFrame{InputJson: payload, HeaderJson: header, CallId: string(call.CallID)}) == nil {
		go sendInput(ctx, stream, t, fail)
	}
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			var broken *inputError
			if errors.As(context.Cause(ctx), &broken) {
				return fmt.Errorf("sdk: %s %s: %w", method, key, broken)
			}
			return rowError(method, key, err)
		}
		arm, err := readArm(frame)
		if err != nil {
			return fmt.Errorf("sdk: %s %s: %w", method, key, err)
		}
		if arm.Chunk == nil || arm.Chunk.Stream != "stdout" || t.Output == nil {
			return fmt.Errorf("sdk: %s %s: the driver sends what this call does not take: %s", method, key, frame.GetStreamJson())
		}
		data, err := base64.StdEncoding.DecodeString(string(arm.Chunk.Data))
		if err != nil {
			return fmt.Errorf("sdk: %s %s: a chunk: %w", method, key, err)
		}
		if _, err := t.Output.Write(data); err != nil {
			return err
		}
	}
}

func sendArm(stream grpc.BidiStreamingClient[pb.TerminalFrame, pb.TerminalFrame], arm spec.StreamWire) error {
	raw, err := json.Marshal(arm)
	if err != nil {
		return err
	}
	return stream.Send(&pb.TerminalFrame{StreamJson: raw})
}

// inputError ends a call whose input broke off, so that the other side never takes a part for the whole.
type inputError struct{ err error }

func (e *inputError) Error() string { return "read the input: " + e.err.Error() }
func (e *inputError) Unwrap() error { return e.err }

// sendInput sends the input and each size, one frame at a time, and then the end of the input.
func sendInput(ctx context.Context, stream grpc.BidiStreamingClient[pb.TerminalFrame, pb.TerminalFrame], t Terminal, fail context.CancelCauseFunc) {
	chunks := make(chan []byte)
	ended := make(chan error, 1)
	go func() {
		if t.Input == nil {
			ended <- io.EOF
			return
		}
		for {
			buf := make([]byte, 32<<10)
			n, err := t.Input.Read(buf)
			if n > 0 {
				select {
				case chunks <- buf[:n]:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				ended <- err
				return
			}
		}
	}()
	sizes := t.Resize
	for {
		var err error
		select {
		case <-ctx.Done():
			return
		case size, ok := <-sizes:
			if !ok {
				sizes = nil
				continue
			}
			err = sendArm(stream, spec.StreamWire{Resize: &size})
		case data := <-chunks:
			err = sendArm(stream, spec.StreamWire{Chunk: &spec.StreamChunk{Stream: "stdin", Data: spec.Base64(base64.StdEncoding.EncodeToString(data))}})
		case err := <-ended:
			if errors.Is(err, io.EOF) {
				_ = stream.CloseSend() // it never fails
				return
			}
			fail(&inputError{err})
			return
		}
		if err != nil {
			return // the call is over
		}
	}
}
