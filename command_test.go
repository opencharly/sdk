package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// echoServer is a plugin with one command. The command writes each argument twice, on both streams,
// from two goroutines at once, and asks the header for its call.
type echoServer struct {
	pb.UnimplementedCharlyServer
	defined func(pb.Charly_RunServer) error // another command in its place
}

func (s echoServer) Run(stream pb.Charly_RunServer) error {
	if s.defined != nil {
		return s.defined(stream)
	}
	return ServeCommand(stream, "echo", func(ctx context.Context, c Command) error {
		if len(c.Args) > 0 && c.Args[0] == "fail" {
			return errors.New("it went wrong")
		}
		if len(c.Args) > 0 && c.Args[0] == "three" {
			return fmt.Errorf("skipped: %w", &ExitCodeError{Code: 3, Err: errors.New("nothing ran")})
		}
		if len(c.Args) > 0 && c.Args[0] == "said" {
			return &ExitCodeError{Code: 2}
		}
		if len(c.Args) > 0 && c.Args[0] == "where" {
			_, err := fmt.Fprintf(c.Stdout, "%s|%s", c.Directory, c.RepoRoot)
			return err
		}
		if len(c.Args) > 0 && c.Args[0] == "form" {
			_, err := io.WriteString(c.Stdout, c.Format)
			return err
		}
		if len(c.Args) > 0 && c.Args[0] == "read" {
			typed := make([]byte, 1)
			n, err := c.Stdin.Read(typed)
			if n == 0 && err == nil {
				return errors.New("a read that gives nothing")
			}
			if err == nil {
				var rest []byte
				rest, err = io.ReadAll(c.Stdin)
				typed = append(typed, rest...)
			}
			if errors.Is(err, io.EOF) {
				err = nil
			}
			if n == 0 {
				typed = nil
			}
			size := <-c.Resize
			_, more := <-c.Resize
			fmt.Fprintf(c.Stdout, "%s|%dx%d|%t", typed, size.Width, size.Height, more)
			return err
		}
		if len(c.Args) > 0 && c.Args[0] == "window" { // before any input is read
			size, more := <-c.Resize
			fmt.Fprintf(c.Stdout, "%dx%d|%t", size.Width, size.Height, more)
			return nil
		}
		if len(c.Args) > 0 && c.Args[0] == "leave" {
			left <- c
			return nil
		}
		if _, ok := CallHeaderFromContext(ctx); !ok {
			return errors.New("the context has no call header")
		}
		var wg sync.WaitGroup
		for _, w := range []io.Writer{c.Stdout, c.Stderr} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for _, a := range c.Args {
					fmt.Fprintln(w, a)
					fmt.Fprintln(w, a)
				}
			}()
		}
		wg.Wait()
		return nil
	})
}

// left is a command whose call has returned, for one that leaves something running.
var left = make(chan Command, 1)

// runResult is what a caller of the row sees.
type runResult struct {
	stdout, stderr string
	exits          []int
	err            error
}

// commandClient serves echoServer over gRPC and returns a function that calls its row and then sends the arms of
// #Stream in `then`.
func commandClient(t *testing.T) func(key, input string, then ...string) runResult {
	return clientOf(t, echoServer{})
}

func echoClient(t *testing.T, server echoServer) pb.CharlyClient {
	t.Helper()
	l := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, server)
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///echo", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewCharlyClient(conn)
}

func clientOf(t *testing.T, server echoServer) func(key, input string, then ...string) runResult {
	t.Helper()
	client := echoClient(t, server)
	return func(key, input string, then ...string) (r runResult) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		stream, err := client.Run(ctx)
		if err != nil {
			return runResult{err: err}
		}
		id := strings.Repeat("a", 32)
		header := `{"call_id":"` + id + `","key":"` + key + `","project":"sha256:` + strings.Repeat("b", 64) + `","deadline":"1m"}`
		if err := stream.Send(&pb.TerminalFrame{HeaderJson: []byte(header), CallId: id, InputJson: []byte(input)}); err != nil {
			return runResult{err: err}
		}
		for _, arm := range then {
			err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(arm)})
			if errors.Is(err, io.EOF) {
				break // the call has ended already, and Recv says how
			}
			if err != nil {
				return runResult{err: err}
			}
		}
		if err := stream.CloseSend(); err != nil {
			return runResult{err: err}
		}
		for {
			frame, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return r
			}
			if err != nil {
				r.err = err
				return r
			}
			var m struct {
				Chunk *struct {
					Stream string `json:"stream"`
					Data   []byte `json:"data"`
				} `json:"chunk"`
				Exit *struct {
					Status int `json:"exit_status"`
				} `json:"exit"`
			}
			if err := json.Unmarshal(frame.GetStreamJson(), &m); err != nil {
				return runResult{err: err}
			}
			switch {
			case m.Chunk != nil && m.Chunk.Stream == "stdout":
				r.stdout += string(m.Chunk.Data)
			case m.Chunk != nil && m.Chunk.Stream == "stderr":
				r.stderr += string(m.Chunk.Data)
			case m.Exit != nil:
				r.exits = append(r.exits, m.Exit.Status)
			}
		}
	}
}

func TestServeCommandStreamsOutputAndExitStatus(t *testing.T) {
	call := commandClient(t)
	for _, c := range []struct {
		name, args, stdout, stderr string
		exit                       int
	}{
		{"output", `["a","b"]`, "a\na\nb\nb\n", "a\na\nb\nb\n", 0},
		{"no arguments", `[]`, "", "", 0},
		{"an error", `["fail"]`, "", "it went wrong\n", 1},
		{"an exit status of its own", `["three"]`, "", "skipped: nothing ran\n", 3},
		{"an exit status and nothing to say", `["said"]`, "", "", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := call("subcommand:echo", `{"config":{"args":`+c.args+`},"directory":"/srv/shop"}`)
			if r.err != nil || r.stdout != c.stdout || r.stderr != c.stderr || len(r.exits) != 1 || r.exits[0] != c.exit {
				t.Fatalf("got %+v, want stdout %q, stderr %q, exit %d", r, c.stdout, c.stderr, c.exit)
			}
		})
	}
}

func TestServeCommandRefusesACallThatIsNotItsOwn(t *testing.T) {
	call := commandClient(t)
	for name, c := range map[string][2]string{
		"another command":       {"subcommand:other", `{"config":{"args":[]},"directory":"/srv"}`},
		"an unknown field":      {"subcommand:echo", `{"config":{"args":[],"flag":true},"directory":"/srv"}`},
		"arguments of a kind":   {"subcommand:echo", `{"config":{"args":"a b"},"directory":"/srv"}`},
		"a field of no request": {"subcommand:echo", `{"config":{"args":[]},"directory":"/srv","later":1}`},
		"no directory":          {"subcommand:echo", `{"config":{"args":[]}}`},
		"a relative directory":  {"subcommand:echo", `{"config":{"args":[]},"directory":"srv"}`},
		"a relative repository": {"subcommand:echo", `{"config":{"args":[]},"directory":"/srv","repo_root":"shop"}`},
	} {
		t.Run(name, func(t *testing.T) {
			r := call(c[0], c[1])
			if status.Code(r.err) != codes.InvalidArgument || len(r.exits) != 0 {
				t.Fatalf("got %+v, want InvalidArgument and no exit status", r)
			}
		})
	}
}

// The command learns where it was typed from the request, whatever the process's own directory is
// (D-PROTO-16).
func TestServeCommandSaysWhereTheCommandRuns(t *testing.T) {
	call := commandClient(t)
	for name, c := range map[string][2]string{
		"in a project":              {`"directory":"/srv/shop/docs","repo_root":"/srv/shop"`, "/srv/shop/docs|/srv/shop"},
		"outside a project":         {`"directory":"/tmp"`, "/tmp|"},
		"a dollar sign in the name": {`"directory":"/srv/a$b","repo_root":"/srv/a$b"`, "/srv/a$b|/srv/a$b"},
	} {
		t.Run(name, func(t *testing.T) {
			r := call("subcommand:echo", `{"config":{"args":["where"]},`+c[0]+`}`)
			if r.err != nil || r.stdout != c[1] {
				t.Fatalf("got %+v, want stdout %q", r, c[1])
			}
		})
	}
}

// TestServeCommandSaysWhichFormWasAskedFor (D-CLI-4): a call that names none asks for text.
func TestServeCommandSaysWhichFormWasAskedFor(t *testing.T) {
	call := commandClient(t)
	for asked, want := range map[string]string{``: "text", `,"format":"text"`: "text", `,"format":"json"`: "json"} {
		if r := call("subcommand:echo", `{"config":{"args":["form"]},"directory":"/srv"`+asked+`}`); r.err != nil || r.stdout != want {
			t.Errorf("%q: got %+v, want %q", asked, r, want)
		}
	}
	if r := call("subcommand:echo", `{"config":{"args":["form"]},"directory":"/srv","format":"xml"}`); status.Code(r.err) != codes.InvalidArgument {
		t.Errorf("a form there is none of: %+v", r)
	}
}

// TestACommandGetsItsArgumentsByName (D-CLI-8): directly for one command, and under the path for one of several.
func TestACommandGetsItsArgumentsByName(t *testing.T) {
	type build struct {
		Box string   `json:"box"`
		Tag []string `json:"tag,omitempty"`
		Dry bool     `json:"dry_run"`
		Job int64    `json:"job,omitempty"`
	}
	one := clientOf(t, echoServer{defined: func(stream pb.Charly_RunServer) error {
		return ServeCommandOf(stream, "build", func(_ context.Context, c Command, a build) error {
			_, err := fmt.Fprintf(c.Stdout, "%s %v %t %d %s %s %d", a.Box, a.Tag, a.Dry, a.Job, c.Format, c.Directory, len(c.Args))
			return err
		})
	}})
	several := clientOf(t, echoServer{defined: func(stream pb.Charly_RunServer) error {
		return ServeCommandTable(stream, "box", func(_ context.Context, c Command, a struct {
			Build *build    `json:"build"`
			Prune *struct{} `json:"cache prune"`
		}) error {
			_, err := fmt.Fprintf(c.Stdout, "%t %t", a.Build != nil && a.Build.Box == "web", a.Prune != nil)
			return err
		})
	}})
	for name, c := range map[string]struct {
		call        func(key, input string, then ...string) runResult
		key, config string
		want        string // empty: the call is refused
	}{
		"one command":               {one, "build", `{"box":"web","tag":["a","b"],"dry_run":true,"job":9007199254740993}`, "web [a b] true 9007199254740993 json /srv 0"},
		"an argument there is none": {one, "build", `{"box":"web","args":["a"]}`, ""},
		"a value of another type":   {one, "build", `{"box":"web","dry_run":"yes"}`, ""},
		"a path":                    {several, "box", `{"build":{"box":"web"}}`, "true false"},
		"a path of two words":       {several, "box", `{"cache prune":{}}`, "false true"},
		"a path there is none":      {several, "box", `{"load":{}}`, ""},
		"no path":                   {several, "box", `{}`, ""},
		"two paths":                 {several, "box", `{"build":{"box":"web"},"cache prune":{}}`, ""},
		"a path without arguments":  {several, "box", `{"build":null}`, ""},
		"an argument beside a path": {several, "box", `{"build":{"box":"web","all":true}}`, ""},
	} {
		r := c.call("subcommand:"+c.key, `{"config":`+c.config+`,"directory":"/srv","format":"json"}`)
		if c.want == "" && (status.Code(r.err) != codes.InvalidArgument || len(r.exits) != 0) || c.want != "" && (r.err != nil || r.stdout != c.want) {
			t.Errorf("%s: got %+v, want %q", name, r, c.want)
		}
	}
}

// Two calls in one process keep their output apart, as the copy of a plugin that core carries needs.
func TestServeCommandKeepsConcurrentCallsApart(t *testing.T) {
	call := commandClient(t)
	const calls = 64
	var wg sync.WaitGroup
	for i := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			want := fmt.Sprintf("call-%d", i)
			r := call("subcommand:echo", `{"config":{"args":["`+want+`"]},"directory":"/srv/shop"}`)
			if line := want + "\n" + want + "\n"; r.err != nil || r.stdout != line || r.stderr != line {
				t.Errorf("call %d got %+v", i, r)
			}
		}()
	}
	wg.Wait()
}

// A command reads what the person types and the size of their window, the last one when there are several, and
// learns when its input is not whole (D-PROTO-10). It has a terminal only when a size comes first (D-PROTO-26).
func TestServeCommandReadsItsInput(t *testing.T) {
	call := commandClient(t)
	const small, large, none = `{"resize":{"width":80,"height":24}}`, `{"resize":{"width":132,"height":43}}`, `{"chunk":{"stream":"stdin","data":""}}`
	for name, c := range map[string]struct {
		then   []string
		stdout string
		stderr string
	}{
		"text and sizes": {[]string{small, `{"chunk":{"stream":"stdin","data":"bG9n"}}`, large, `{"chunk":{"stream":"stdin","data":"aW4="}}`}, "login|132x43|false", ""},
		"nothing":        {nil, "|0x0|false", ""},
		"no terminal":    {[]string{none, `{"chunk":{"stream":"stdin","data":"aW4="}}`}, "in|0x0|false", ""},
		"a late size":    {[]string{none, small}, "|0x0|false", "a size comes first or not at all"},
		"an output":      {[]string{small, `{"chunk":{"stream":"stdout","data":"bG9n"}}`}, "|80x24|false", "stdin and sizes only"},
		"no base64":      {[]string{small, `{"chunk":{"stream":"stdin","data":"Y"}}`}, "|80x24|false", "a chunk of the input"},
		"no such letter": {[]string{small, `{"chunk":{"stream":"stdin","data":"%"}}`}, "|80x24|false", "chunk.data"},
		"no message":     {[]string{small, `[]`}, "|80x24|false", "#Stream: "},
	} {
		t.Run(name, func(t *testing.T) {
			r := call("subcommand:echo", `{"config":{"args":["read"]},"directory":"/srv"}`, c.then...)
			if r.err != nil || r.stdout != c.stdout || !strings.Contains(r.stderr, c.stderr) || (r.stderr == "") != (c.stderr == "") {
				t.Fatalf("got %+v, want stdout %q, stderr %q", r, c.stdout, c.stderr)
			}
		})
	}
}

// A command learns at once whether it has a terminal, while the person types nothing (D-PROTO-26).
func TestACommandLearnsWhetherItHasATerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	client := echoClient(t, echoServer{})
	id := strings.Repeat("a", 32)
	header := `{"call_id":"` + id + `","key":"subcommand:echo","project":"sha256:` + strings.Repeat("b", 64) + `","deadline":"1m"}`
	for first, want := range map[string]string{
		`{"resize":{"width":80,"height":24}}`:        `{"chunk":{"data":"ODB4MjR8dHJ1ZQ==","stream":"stdout"}}`, // 80x24|true
		`{"chunk":{"stream":"stdin","data":""}}`:     `{"chunk":{"data":"MHgwfGZhbHNl","stream":"stdout"}}`,     // 0x0|false
		`{"chunk":{"stream":"stdin","data":"bG9n"}}`: `{"chunk":{"data":"MHgwfGZhbHNl","stream":"stdout"}}`,
	} {
		stream, err := client.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, frame := range []*pb.TerminalFrame{
			{HeaderJson: []byte(header), CallId: id, InputJson: []byte(`{"config":{"args":["window"]},"directory":"/srv"}`)}, {StreamJson: []byte(first)},
		} {
			if err := stream.Send(frame); err != nil {
				t.Fatal(err)
			}
		}
		if frame, err := stream.Recv(); err != nil || string(frame.GetStreamJson()) != want {
			t.Errorf("after %s it writes %s, %v, want %s", first, frame.GetStreamJson(), err, want)
		}
	}
}

// What a command leaves running neither writes into a call that is over nor waits for its input.
func TestNothingPassesAfterTheCall(t *testing.T) {
	r := commandClient(t)("subcommand:echo", `{"config":{"args":["leave"]},"directory":"/srv"}`, `{"chunk":{"stream":"stdin","data":"bG9n"}}`)
	if r.err != nil || len(r.exits) != 1 || r.exits[0] != 0 {
		t.Fatalf("the call ended with %+v, want the exit status 0", r)
	}
	c := <-left
	if _, err := io.WriteString(c.Stdout, "late"); !errors.Is(err, errCallOver) {
		t.Errorf("a late write ends with %v", err)
	}
	if n, err := c.Stdin.Read(make([]byte, 8)); n != 0 || !errors.Is(err, errCallOver) {
		t.Errorf("a late read gets %d bytes and %v", n, err)
	}
}
