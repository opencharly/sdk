package plugintest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// core stands between a command and the driver, as core does: it takes the caller request under the key of the
// kind and calls the driver with the node.
type core struct{ pb.CharlyClient }

type coreStream struct {
	grpc.BidiStreamingClient[pb.TerminalFrame, pb.TerminalFrame]
	asked bool
}

func (c core) Copy(ctx context.Context, _ ...grpc.CallOption) (pb.Charly_CopyClient, error) {
	s, err := c.CharlyClient.Copy(ctx)
	return &coreStream{BidiStreamingClient: s}, err
}

func (c core) Console(ctx context.Context, _ ...grpc.CallOption) (pb.Charly_ConsoleClient, error) {
	s, err := c.CharlyClient.Console(ctx)
	return &coreStream{BidiStreamingClient: s}, err
}

func (s *coreStream) Send(f *pb.TerminalFrame) error {
	if s.asked {
		return s.BidiStreamingClient.Send(f)
	}
	s.asked = true
	request := bytes.TrimSuffix(f.GetInputJson(), []byte("}"))
	return s.BidiStreamingClient.Send(&pb.TerminalFrame{CallId: f.GetCallId(),
		InputJson:  append(request, `,"body":{},"reference":{}}`...),
		HeaderJson: bytes.Replace(f.GetHeaderJson(), []byte("kind:box"), []byte("driver:box"), 1)})
}

func caller(t *testing.T) (context.Context, *sdk.Executor) {
	plugin := Start(t, "./testdata/driver", nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute) // a side that waits for nothing fails the test
	t.Cleanup(cancel)
	return sdk.ContextWithCallHeader(ctx, header("subcommand:cp")), sdk.NewInProcExecutor(core{plugin}, "")
}

// lacks says which of the words an error does not have.
func lacks(err error, words ...string) []string {
	said := ""
	if err != nil {
		raw, _ := json.Marshal(callerror.Answer(err))
		said = err.Error() + string(raw)
	}
	var missing []string
	for _, w := range words {
		if !strings.Contains(said, w) {
			missing = append(missing, w)
		}
	}
	return missing
}

// TestACopyIsWholeOrFails (D-VENUE-6): the archive arrives as it was sent, in both directions, and one that
// breaks off is never taken for a whole one.
func TestACopyIsWholeOrFails(t *testing.T) {
	ctx, host := caller(t)
	sent := bytes.Repeat([]byte("an archive, longer than one frame\n"), 10_000)
	if err := host.Copy(ctx, "kind:box", spec.CopyRequest{Identity: "web", Into: "/srv"}, sdk.Terminal{Input: bytes.NewReader(sent)}); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := host.Copy(ctx, "kind:box", spec.CopyRequest{Identity: "web", From: "/srv"}, sdk.Terminal{Output: &got}); err != nil || !bytes.Equal(got.Bytes(), sent) {
		t.Errorf("%d bytes of %d came back, %v", got.Len(), len(sent), err)
	}

	broken := io.MultiReader(strings.NewReader("a part"), errReader{errors.New("the disk is gone")})
	err := host.Copy(ctx, "kind:box", spec.CopyRequest{Identity: "web", Into: "/half"}, sdk.Terminal{Input: broken})
	if missing := lacks(err, "the disk is gone"); missing != nil {
		t.Errorf("an archive that breaks off: %v lacks %q", err, missing)
	}
	for name, c := range map[string]struct {
		key  string
		in   spec.CopyRequest
		fail []string
	}{
		"what the broken copy left": {"kind:box", spec.CopyRequest{Identity: "web", From: "/half"}, []string{"not_found", "/half", "web"}},
		"both directions":           {"kind:box", spec.CopyRequest{Identity: "web", Into: "/a", From: "/b"}, []string{"#CopyRequest"}},
		"no direction":              {"kind:box", spec.CopyRequest{Identity: "web"}, []string{"#CopyRequest"}},
		"the key of a driver":       {"driver:box", spec.CopyRequest{Identity: "web", From: "/srv"}, []string{"driver:box"}},
	} {
		if err := host.Copy(ctx, c.key, c.in, sdk.Terminal{Output: io.Discard}); err == nil || lacks(err, c.fail...) != nil {
			t.Errorf("%s: %v lacks %q", name, err, lacks(err, c.fail...))
		}
	}
	if err := host.Copy(ctx, "kind:box", spec.CopyRequest{Identity: "web", From: "/srv"}, sdk.Terminal{}); err == nil {
		t.Error("an archive that nothing takes is dropped in silence")
	}
}

// TestAConsoleIsATerminal (D-VENUE-5, D-VENUE-6): both sides talk in turn, the driver sees the window, and the
// caller leaves by ending its call or its input.
func TestAConsoleIsATerminal(t *testing.T) {
	for name, leave := range map[string]func(*io.PipeWriter, context.CancelFunc){
		"the input ends": func(in *io.PipeWriter, _ context.CancelFunc) { _ = in.Close() },
		"the call ends":  func(_ *io.PipeWriter, cancel context.CancelFunc) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			ctx, host := caller(t)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			in, typed := io.Pipe()
			shown, out := io.Pipe()
			sizes := make(chan spec.StreamResize)
			ended := make(chan error, 1)
			go func() {
				err := host.Console(ctx, "kind:box", spec.NodeRequest{Identity: "web"}, sdk.Terminal{Input: in, Output: out, Resize: sizes})
				_, _ = in.Close(), out.Close() // neither fails; whoever still types or looks learns of the end
				ended <- err
			}()
			screen := bufio.NewReader(shown)
			say := func(line, want string) {
				t.Helper()
				if _, err := io.WriteString(typed, line+"\n"); err != nil {
					t.Fatal(err)
				}
				if got, err := screen.ReadString('\n'); err != nil || got != want+"\n" {
					t.Errorf("to %q the console says %q, %v", line, got, err)
				}
			}
			say("login", "LOGIN")
			select {
			case sizes <- spec.StreamResize{Width: 132, Height: 43}:
			case <-ctx.Done():
				t.Fatal("nothing takes the size of the window")
			}
			say("size", "132x43")
			leave(typed, cancel)
			if err := <-ended; (err != nil) != (name == "the call ends") {
				t.Errorf("it ends with %v", err)
			}
		})
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }
