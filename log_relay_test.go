package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// logCore is core for the `log` row alone.
type logCore struct {
	pb.CharlyClient
	frames []*pb.StreamFrame
	err    error
	asked  []*pb.LogInput
}

func (c *logCore) Log(_ context.Context, in *pb.LogInput, _ ...grpc.CallOption) (pb.Charly_LogClient, error) {
	c.asked = append(c.asked, in)
	return &logFrames{frames: c.frames, err: c.err}, nil
}

type logFrames struct {
	grpc.ClientStream
	frames []*pb.StreamFrame
	err    error
}

func (f *logFrames) Recv() (*pb.StreamFrame, error) {
	if len(f.frames) == 0 {
		if f.err != nil {
			return nil, f.err
		}
		return nil, io.EOF
	}
	next := f.frames[0]
	f.frames = f.frames[1:]
	return next, nil
}

func chunkFrame(stream, data string) *pb.StreamFrame {
	return &pb.StreamFrame{StreamJson: []byte(`{"chunk":{"stream":"` + stream + `","data":"` + base64.StdEncoding.EncodeToString([]byte(data)) + `"}}`)}
}

var doneFrame = &pb.StreamFrame{ReplyJson: []byte(`{}`)}

// TestLogWritesEachChunkToItsStream: the request is #LogRequest under the key of the node's kind.
func TestLogWritesEachChunkToItsStream(t *testing.T) {
	core := &logCore{frames: []*pb.StreamFrame{chunkFrame("stdout", "one\n"), chunkFrame("stderr", "bad\n"), chunkFrame("stdout", "two\n"), doneFrame}}
	var out, errs bytes.Buffer
	err := NewInProcExecutor(core, "").Log(relayTestCtx(), "kind:pod", spec.LogRequest{Identity: "web", Follow: true}, &out, &errs)
	if err != nil || out.String() != "one\ntwo\n" || errs.String() != "bad\n" {
		t.Errorf("stdout %q, stderr %q, error %v", out.String(), errs.String(), err)
	}
	if len(core.asked) != 1 || string(core.asked[0].GetLog()) != `{"identity":"web","follow":true}` || relayKeyOf(t, core.asked[0].GetHeaderJson()) != "kind:pod" {
		t.Errorf("core was asked %v", core.asked)
	}
}

type refusingWriter struct{}

func (refusingWriter) Write([]byte) (int, error) { return 0, errors.New("the pipe is closed") }

// TestLogTakesNoOtherAnswer: what core ends the call with is passed on, and an answer that is none of the call's is an
// error.
func TestLogTakesNoOtherAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		core logCore
		out  io.Writer
		want string
	}{
		"core refuses it":  {logCore{err: callerror.Errorf("not_found", "no node of the call")}, io.Discard, "not_found: no node of the call"},
		"no result":        {logCore{frames: []*pb.StreamFrame{chunkFrame("stdout", "x")}}, io.Discard, "without the output"},
		"a result of data": {logCore{frames: []*pb.StreamFrame{{ReplyJson: []byte(`{"lines":1}`)}}}, io.Discard, "#Done"},
		"a chunk of stdin": {logCore{frames: []*pb.StreamFrame{chunkFrame("stdin", "x"), doneFrame}}, io.Discard, "does not take"},
		"a resize":         {logCore{frames: []*pb.StreamFrame{{StreamJson: []byte(`{"resize":{"width":80,"height":24}}`)}, doneFrame}}, io.Discard, "does not take"},
		"a write fails":    {logCore{frames: []*pb.StreamFrame{chunkFrame("stdout", "x"), doneFrame}}, refusingWriter{}, "the pipe is closed"},
	} {
		err := NewInProcExecutor(&c.core, "").Log(relayTestCtx(), "kind:pod", spec.LogRequest{Identity: "web"}, c.out, io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want one with %q", name, err, c.want)
		}
	}
}
