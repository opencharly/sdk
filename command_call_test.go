package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// startsOn runs RunCommand against a host that answers with serve.
func startsOn(t *testing.T, serve func(pb.Charly_RunServer) error, stdio CommandIO) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(ContextWithCallHeader(t.Context(), []byte(
		`{"call_id":"`+strings.Repeat("a", 32)+`","key":"subcommand:ask","project":"sha256:`+strings.Repeat("b", 64)+`","deadline":"1m"}`)), 20*time.Second)
	defer cancel()
	host := NewInProcExecutor(echoClient(t, echoServer{defined: serve}), "")
	return host.RunCommand(ctx, "subcommand:strata.status", spec.RunInput{Config: spec.Opaque{"deep": true}, Directory: "/work", Format: "json"}, stdio)
}

func says(stream pb.Charly_RunServer, frames ...string) error {
	for _, frame := range frames {
		if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(frame)}); err != nil {
			return err
		}
	}
	return nil
}

// TestAPluginStartsACommand (D-PROTO-25): the key of the request names the command, its input and output go through, and
// its status is that of the error.
func TestAPluginStartsACommand(t *testing.T) {
	input := strings.Repeat("a line\n", 20000)
	var out, errOut, got bytes.Buffer
	err := startsOn(t, func(stream pb.Charly_RunServer) error {
		call, err := ReceiveTerminalCall(stream)
		if err != nil {
			return err
		}
		if key := call.Header().Key; key != "subcommand:strata.status" {
			t.Errorf("the key is %s", key)
		}
		if want := `{"config":{"deep":true},"directory":"/work","format":"json"}`; string(call.Input()) != want {
			t.Errorf("the request is %s, want %s", call.Input(), want)
		}
		for {
			frame, err := call.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			var m struct{ Chunk struct{ Data []byte } }
			if err := json.Unmarshal(frame.GetStreamJson(), &m); err != nil {
				return err
			}
			got.Write(m.Chunk.Data)
		}
		return says(stream, `{"chunk":{"stream":"stdout","data":"b3V0"}}`, `{"chunk":{"stream":"stderr","data":"ZXJy"}}`, `{"exit":{"exit_status":3}}`)
	}, CommandIO{Stdin: strings.NewReader(input), Stdout: &out, Stderr: &errOut})
	var exit *ExitCodeError
	if !errors.As(err, &exit) || exit.Code != 3 {
		t.Errorf("it ended with 3, the call with %v", err)
	}
	if out.String() != "out" || errOut.String() != "err" || got.String() != input {
		t.Errorf("stdout %q, stderr %q, %d bytes of input of %d", &out, &errOut, got.Len(), len(input))
	}
}

// TestACommandWithoutInputSeesItsEnd: and what nobody wants to read is dropped.
func TestACommandWithoutInputSeesItsEnd(t *testing.T) {
	err := startsOn(t, func(stream pb.Charly_RunServer) error {
		if _, err := stream.Recv(); err != nil {
			return err
		}
		if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
			t.Errorf("the input: %v, want its end", err)
		}
		return says(stream, `{"chunk":{"stream":"stdout","data":"b3V0"}}`, `{"exit":{"exit_status":0}}`)
	}, CommandIO{})
	if err != nil {
		t.Error(err)
	}
}

// TestAStartedCommandSeesTheWindow (D-PROTO-10): its size goes with the input, here before the input ends.
func TestAStartedCommandSeesTheWindow(t *testing.T) {
	sizes := make(chan spec.StreamResize, 1)
	sizes <- spec.StreamResize{Width: 120, Height: 40}
	typed, ends := io.Pipe()
	err := startsOn(t, func(stream pb.Charly_RunServer) error {
		if _, err := stream.Recv(); err != nil {
			return err
		}
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		if got := string(frame.GetStreamJson()); got != `{"resize":{"height":40,"width":120}}` {
			t.Errorf("the window: %s", got)
		}
		_ = ends.Close()
		if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
			t.Errorf("after the input: %v, want its end", err)
		}
		return says(stream, `{"exit":{"exit_status":0}}`)
	}, CommandIO{Stdin: typed, Resize: sizes})
	if err != nil {
		t.Error(err)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("the disk is full") }

// TestAStartedCommandThatDoesNotEndWellIsAnError: none of these passes as success, and the command ends with each.
func TestAStartedCommandThatDoesNotEndWellIsAnError(t *testing.T) {
	waits := func(stream pb.Charly_RunServer) error { <-stream.Context().Done(); return nil }
	for name, c := range map[string]struct {
		serve func(pb.Charly_RunServer) error
		stdio CommandIO
		want  string
		code  codes.Code
	}{
		"no exit":       {func(stream pb.Charly_RunServer) error { return says(stream) }, CommandIO{}, "without an exit status", codes.Internal},
		"no such frame": {func(stream pb.Charly_RunServer) error { _ = says(stream, `{"exit":{}}`); return waits(stream) }, CommandIO{}, "exit_status", codes.InvalidArgument},
		"no base64": {func(stream pb.Charly_RunServer) error {
			return says(stream, `{"chunk":{"stream":"stdout","data":"b"}}`)
		}, CommandIO{Stdout: io.Discard}, "data", codes.InvalidArgument},
		"no base64, and nobody reads it": {func(stream pb.Charly_RunServer) error {
			return says(stream, `{"chunk":{"stream":"stderr","data":"b"}}`)
		}, CommandIO{}, "data", codes.InvalidArgument},
		"a full disk": {func(stream pb.Charly_RunServer) error {
			_ = says(stream, `{"chunk":{"stream":"stdout","data":"b3V0"}}`)
			return waits(stream)
		}, CommandIO{Stdout: brokenWriter{}}, "the disk is full", codes.Internal},
		"an unread input":  {waits, CommandIO{Stdin: iotest.ErrReader(errors.New("the file is gone"))}, "the file is gone", codes.Internal},
		"a denied request": {func(pb.Charly_RunServer) error { return callerror.Errorf("invalid", "it lists no run") }, CommandIO{}, "it lists no run", codes.InvalidArgument},
	} {
		err := startsOn(t, c.serve, c.stdio)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "subcommand:strata.status") {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if code := status.Code(callerror.Answer(err)); code != c.code {
			t.Errorf("%s: the code is %s, want %s", name, code, c.code)
		}
	}
}

// TestACommandIsStartedInACallOnly (D-PROTO-12): without the header of the call it serves, a plugin starts nothing.
func TestACommandIsStartedInACallOnly(t *testing.T) {
	err := NewInProcExecutor(nil, "").RunCommand(t.Context(), "subcommand:x", spec.RunInput{}, CommandIO{})
	if err == nil || !strings.Contains(err.Error(), "header") {
		t.Error(err)
	}
}

// TestACommandThatCannotStartIsAnError: arguments that are no JSON, and a call that has ended.
func TestACommandThatCannotStartIsAnError(t *testing.T) {
	ended, end := context.WithCancel(t.Context())
	end()
	for name, c := range map[string]struct {
		ctx    context.Context
		config spec.Opaque
		want   string
	}{
		"no JSON":          {t.Context(), spec.Opaque{"deep": make(chan int)}, "marshal input"},
		"a call that ends": {ended, spec.Opaque{}, "context canceled"},
	} {
		ctx := ContextWithCallHeader(c.ctx, []byte(`{"call_id":"`+strings.Repeat("a", 32)+`","key":"subcommand:ask","project":"sha256:`+strings.Repeat("b", 64)+`","deadline":"1m"}`))
		host := NewInProcExecutor(echoClient(t, echoServer{defined: func(pb.Charly_RunServer) error {
			t.Errorf("%s: the command starts", name)
			return nil
		}}), "")
		err := host.RunCommand(ctx, "subcommand:strata.status", spec.RunInput{Config: c.config}, CommandIO{})
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "subcommand:strata.status") {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
