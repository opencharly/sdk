package sdk

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// coreCall is core at the other end of a copy or a command. It keeps what it is sent, takes at most `takes` frames, and answers
// with `answer` until that is closed and then with `end`.
type coreCall struct {
	pb.CharlyClient
	grpc.BidiStreamingClient[pb.TerminalFrame, pb.TerminalFrame]
	refuses error
	takes   int
	answer  chan string
	end     error

	ctx  context.Context
	mu   sync.Mutex
	sent []string
	over bool // the input has ended
}

func (c *coreCall) Copy(ctx context.Context, _ ...grpc.CallOption) (pb.Charly_CopyClient, error) {
	if c.refuses != nil {
		return nil, c.refuses
	}
	c.ctx = ctx
	return c, nil
}

func (c *coreCall) Run(ctx context.Context, _ ...grpc.CallOption) (pb.Charly_RunClient, error) {
	c.ctx = ctx
	return c, nil
}

func (c *coreCall) Send(f *pb.TerminalFrame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, string(f.GetStreamJson()))
	if len(c.sent) > c.takes {
		return io.EOF
	}
	return nil
}

func (c *coreCall) CloseSend() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.over = true
	return nil
}

func (c *coreCall) Recv() (*pb.TerminalFrame, error) {
	select {
	case arm, more := <-c.answer:
		if !more {
			return nil, c.end
		}
		return &pb.TerminalFrame{StreamJson: []byte(arm)}, nil
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
}

func (c *coreCall) received() ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sent[min(1, len(c.sent)):], c.over // without the request
}

const copyHeader = `{"call_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","key":"subcommand:cp","project":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","deadline":"1m"}`

func (c *coreCall) copy(ctx context.Context, t Terminal) error {
	return NewInProcExecutor(c, "").Copy(ContextWithCallHeader(ctx, []byte(copyHeader)), "kind:box", spec.CopyRequest{Identity: "web", From: "/srv"}, t)
}

func answers(arms ...string) chan string {
	answer := make(chan string, len(arms))
	for _, arm := range arms {
		answer <- arm
	}
	close(answer)
	return answer
}

// reads is an input that gives each part it gets, and what `last` says when there is none.
type reads struct {
	part chan string
	last error
}

func (r reads) Read(p []byte) (int, error) {
	if part, more := <-r.part; more {
		return copy(p, part), nil
	}
	return 0, r.last
}

type refusing struct{ err error }

func (r refusing) Write([]byte) (int, error) { return 0, r.err }

// TestACallerTakesOnlyTheOutputOfACall (D-PROTO-6, D-PROTO-10): what a driver sends that is no output ends the call
// with an error that says what is wrong, and never counts as an archive.
func TestACallerTakesOnlyTheOutputOfACall(t *testing.T) {
	full := errors.New("the disk is full")
	for name, c := range map[string]struct {
		core *coreCall
		out  io.Writer
		want string
	}{
		"output":              {&coreCall{answer: answers(`{"chunk":{"stream":"stdout","data":"YQ=="}}`), end: io.EOF}, io.Discard, ""},
		"no message":          {&coreCall{answer: answers(`[]`), end: io.EOF}, io.Discard, "#Stream: "},
		"no arm":              {&coreCall{answer: answers(`{}`), end: io.EOF}, io.Discard, "#Stream: "},
		"a size":              {&coreCall{answer: answers(`{"resize":{"width":1,"height":1}}`), end: io.EOF}, io.Discard, "does not take"},
		"another stream":      {&coreCall{answer: answers(`{"chunk":{"stream":"stderr","data":"YQ=="}}`), end: io.EOF}, io.Discard, "does not take"},
		"no base64":           {&coreCall{answer: answers(`{"chunk":{"stream":"stdout","data":"Y"}}`), end: io.EOF}, io.Discard, "a chunk"},
		"no such letter":      {&coreCall{answer: answers(`{"chunk":{"stream":"stdout","data":"%"}}`), end: io.EOF}, io.Discard, "chunk.data"},
		"an output that ends": {&coreCall{answer: answers(`{"chunk":{"stream":"stdout","data":"YQ=="}}`), end: io.EOF}, refusing{full}, "the disk is full"},
		"an error of core":    {&coreCall{answer: answers(), end: status.Error(codes.Unavailable, "core is gone")}, io.Discard, "core is gone"},
		"a call core refuses": {&coreCall{refuses: status.Error(codes.Unavailable, "no such row")}, io.Discard, "no such row"},
	} {
		t.Run(name, func(t *testing.T) {
			c.core.takes = 1
			err := c.core.copy(t.Context(), Terminal{Output: c.out})
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	core := coreCall{answer: answers(), end: io.EOF}
	if err := NewInProcExecutor(&core, "").Copy(t.Context(), "kind:box", spec.CopyRequest{Identity: "web", From: "/srv"}, Terminal{}); err == nil {
		t.Error("a copy outside a served call was sent")
	}
}

// TestSizesMayEndBeforeTheInput: a command hands its Resize on, which closes. The call sends each size once and goes
// on with the input.
func TestSizesMayEndBeforeTheInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core := coreCall{takes: 1 << 10, answer: make(chan string), end: io.EOF}
		in := reads{part: make(chan string), last: io.EOF}
		sizes := make(chan spec.StreamResize)
		ended := make(chan error)
		go func() { ended <- core.copy(t.Context(), Terminal{Input: in, Output: io.Discard, Resize: sizes}) }()
		sizes <- spec.StreamResize{Width: 80, Height: 24}
		close(sizes)
		for range 100 {
			in.part <- "a"
		}
		close(in.part)
		synctest.Wait()
		close(core.answer)
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
		sent, over := core.received()
		var resized []string
		for _, arm := range sent {
			if strings.Contains(arm, "resize") {
				resized = append(resized, arm)
			}
		}
		if len(sent) != 101 || len(resized) != 1 || !strings.Contains(resized[0], `"width":80`) || !over {
			t.Errorf("sent %d frames, the sizes %v, ended %t", len(sent), resized, over)
		}
	})
}

// TestNothingIsLeftOfACallThatIsOver: when core ends a call, nobody takes a size or a part of the input any more, and
// nothing waits. synctest fails the test when a goroutine of the call is left.
func TestNothingIsLeftOfACallThatIsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core := coreCall{takes: 1 << 10, answer: answers(), end: io.EOF}
		in := reads{part: make(chan string), last: io.EOF}
		sizes := make(chan spec.StreamResize)
		if err := core.copy(t.Context(), Terminal{Input: in, Resize: sizes}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case sizes <- spec.StreamResize{Width: 1, Height: 1}:
			t.Error("a call that is over takes a size")
		default:
		}
		in.part <- "the read that was under way"
		synctest.Wait()
		if sent, over := core.received(); len(sent) != 0 || over {
			t.Errorf("sent %v after the call, ended %t", sent, over)
		}
	})
}

// TestACallThatTakesNoMoreGetsNoMore: a send fails only when the call is over. Nothing is sent after it, and the caller
// gets the reason core gives.
func TestACallThatTakesNoMoreGetsNoMore(t *testing.T) {
	for name, c := range map[string]struct{ takes, sent, read int }{
		"at the request": {0, 0, 0},
		"at the input":   {1, 1, 2}, // the second part is read, and nobody takes it
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				core := coreCall{takes: c.takes, answer: make(chan string), end: status.Error(codes.Unavailable, "the box is gone")}
				in := reads{part: make(chan string, 3), last: io.EOF}
				for range 3 {
					in.part <- "a"
				}
				ended := make(chan error)
				go func() { ended <- core.copy(t.Context(), Terminal{Input: in}) }()
				synctest.Wait()
				if sent, _ := core.received(); len(sent) != c.sent || 3-len(in.part) != c.read {
					t.Errorf("%d frames went out and %d parts were read, want %d and %d", len(sent), 3-len(in.part), c.sent, c.read)
				}
				close(core.answer)
				if err := <-ended; err == nil || !strings.Contains(err.Error(), "the box is gone") {
					t.Errorf("it ends with %v", err)
				}
			})
		})
	}
}

// driverCaller is core at the other end of a method that streams both ways: it sends the frames it has, and keeps
// what the driver answers.
type driverCaller struct {
	grpc.BidiStreamingServer[pb.TerminalFrame, pb.TerminalFrame]
	ctx    context.Context
	frames []*pb.TerminalFrame
	end    error // what comes after the frames, io.EOF when nil
	got    []string
}

func (c *driverCaller) Context() context.Context { return c.ctx }

func (c *driverCaller) Send(f *pb.TerminalFrame) error {
	c.got = append(c.got, string(f.GetStreamJson()))
	return nil
}

func (c *driverCaller) Recv() (*pb.TerminalFrame, error) {
	if len(c.frames) == 0 {
		return nil, cmp.Or(c.end, io.EOF)
	}
	next := c.frames[0]
	c.frames = c.frames[1:]
	return next, nil
}

// TestADriverRefusesACopyThatIsNotOne: a driver without the method, a call without a request, one for another driver
// and one with another input get an error, and the method does not run (D-ROLE-1, D-PROTO-6).
func TestADriverRefusesACopyThatIsNotOne(t *testing.T) {
	header := strings.Replace(copyHeader, "subcommand:cp", "driver:box", 1)
	const node = `{"identity":"web","body":{},"reference":{}`
	request := func(header, input string) []*pb.TerminalFrame {
		return []*pb.TerminalFrame{{CallId: strings.Repeat("a", 32), HeaderJson: []byte(header), InputJson: []byte(input)}}
	}
	ran := 0
	serves := DriverMethods{Copy: func(_ context.Context, _ spec.CopyInput, to Terminal) error {
		ran++
		_, err := to.Output.Write([]byte("a"))
		return err
	}}
	for name, c := range map[string]struct {
		serve  DriverMethods
		frames []*pb.TerminalFrame
		want   string
	}{
		"a copy":                 {serves, request(header, node+`,"from":"/srv"}`), ""},
		"a method it lacks":      {DriverMethods{}, request(header, node+`,"from":"/srv"}`), "does not serve this method"},
		"no request":             {serves, nil, "missing first frame"},
		"another driver":         {serves, request(strings.Replace(header, ":box", ":pot", 1), node+`,"from":"/srv"}`), "driver:pot"},
		"the input of a console": {serves, request(header, node+`}`), "#CopyInput"},
	} {
		t.Run(name, func(t *testing.T) {
			ran = 0
			call := &driverCaller{ctx: t.Context(), frames: c.frames}
			err := (&DriverRow{word: "box", serve: c.serve}).Copy(call)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
			if (ran == 1) != (c.want == "") {
				t.Errorf("the method ran %d times", ran)
			}
			if sent := strings.Join(call.got, ""); c.want == "" && !strings.Contains(sent, base64.StdEncoding.EncodeToString([]byte("a"))) {
				t.Errorf("the driver sent %q", sent)
			}
		})
	}
}

// TestADriverLearnsWhyItsInputEnded: a call that breaks off is no end of the input (D-VENUE-6).
func TestADriverLearnsWhyItsInputEnded(t *testing.T) {
	for _, end := range []error{nil, errors.New("the line is cut")} {
		var got error
		row := NewDriverRow("box", DriverMethods{Copy: func(_ context.Context, _ spec.CopyInput, from Terminal) error {
			_, got = io.ReadAll(from.Input)
			return nil
		}})
		call := &driverCaller{ctx: t.Context(), end: end, frames: []*pb.TerminalFrame{{CallId: strings.Repeat("a", 32),
			HeaderJson: []byte(strings.Replace(copyHeader, "subcommand:cp", "driver:box", 1)),
			InputJson:  []byte(`{"identity":"web","body":{},"reference":{},"into":"/srv"}`)}}}
		if err := row.Copy(call); err != nil || !errors.Is(got, end) {
			t.Errorf("a call that ends with %v: the driver reads %v, %v", end, got, err)
		}
	}
}

// TestNothingPassesAfterAMethod: what a driver leaves running neither writes into a call that is over nor reads from
// it, and the frames it did not take stay where they are.
func TestNothingPassesAfterAMethod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var left Terminal
		row := NewDriverRow("box", DriverMethods{Copy: func(_ context.Context, _ spec.CopyInput, to Terminal) error {
			left = to
			synctest.Wait() // the first part of the input is there, and nobody takes it
			return nil
		}})
		call := &driverCaller{ctx: t.Context(), frames: []*pb.TerminalFrame{{CallId: strings.Repeat("a", 32),
			HeaderJson: []byte(strings.Replace(copyHeader, "subcommand:cp", "driver:box", 1)),
			InputJson:  []byte(`{"identity":"web","body":{},"reference":{},"into":"/srv"}`)}}}
		for range 3 {
			call.frames = append(call.frames, &pb.TerminalFrame{StreamJson: []byte(`{"chunk":{"stream":"stdin","data":"YQ=="}}`)})
		}
		if err := row.Copy(call); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(call.frames) != 2 {
			t.Errorf("%d frames are left of 3, want 2", len(call.frames))
		}
		if _, err := left.Output.Write([]byte("late")); !errors.Is(err, errCallOver) || call.got != nil {
			t.Errorf("a late write ends with %v and sends %v", err, call.got)
		}
		if n, err := left.Input.Read(make([]byte, 8)); n != 0 || !errors.Is(err, errCallOver) {
			t.Errorf("a late read gets %d bytes and %v", n, err)
		}
	})
}
