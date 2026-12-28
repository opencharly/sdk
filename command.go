package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Command is one call of a plugin's command: what the person typed after the word, where they typed
// it, and where the output of this call goes. A command uses these and never the process's own
// working directory or output: a built-in plugin shares its process with core and with every other
// call (D-CORE-4), a fetched one runs in a directory core chose (D-PROTO-16), and a plugin's stdout
// is not part of the protocol (D-PROTO-10).
type Command struct {
	Args      []string                 // the words, of a command whose definition is a list `args`
	Format    string                   // the form of its output somebody asked for, "text" or "json" (D-CLI-4)
	Directory string                   // a relative path in Args is relative to it
	RepoRoot  string                   // the root of the call's project; empty when the command runs outside one
	Stdin     io.Reader                // what the person types or pipes in; it ends with io.EOF
	Resize    <-chan spec.StreamResize // the size of their terminal, there with the first message, and each change of it; closed with Stdin, and at once where there is no terminal (D-PROTO-26)
	Stdout    io.Writer
	Stderr    io.Writer
}

// ServeCommand answers the `run` row of the key `subcommand:<word>`: it validates the call, runs the
// command, and streams its output and its exit status. An error of the command is written to stderr
// and is exit status 1, or the status an *ExitCodeError carries. The context holds the call header,
// so a request the command sends to core belongs to this call (D-PROTO-12).
//
// This is the command whose definition is a list `args`. One with arguments of its own is a ServeCommandOf, and a word with
// several commands a ServeCommandTable.
func ServeCommand(stream pb.Charly_RunServer, word string, run func(context.Context, Command) error) error {
	return ServeCommandOf(stream, word, func(ctx context.Context, c Command, words struct {
		Args []string `json:"args"`
	}) error {
		c.Args = words.Args
		return run(ctx, c)
	})
}

// ServeCommandOf is ServeCommand for a command that defines its arguments (D-CLI-8). A is the Go type of its `config`,
// generated from its `argument`. A name A does not have is refused.
func ServeCommandOf[A any](stream pb.Charly_RunServer, word string, run func(context.Context, Command, A) error) error {
	return serveCommand(stream, word, func(spec.Opaque) error { return nil }, run)
}

// ServeCommandTable is ServeCommand for a word with several commands, a `#CommandTable` (D-CLI-8). A is a struct with a
// pointer for each path, under the path as its json name, to the type generated from the arguments of that command. The
// one that is set is the command that was typed; a `config` that names none of them, or two, is refused.
func ServeCommandTable[A any](stream pb.Charly_RunServer, word string, run func(context.Context, Command, A) error) error {
	return serveCommand(stream, word, func(config spec.Opaque) error {
		if len(config) != 1 {
			return fmt.Errorf("#RunInput.config: it names %d commands, not one", len(config))
		}
		for path, arguments := range config {
			if arguments == nil {
				return fmt.Errorf("#RunInput.config: %q has no arguments", path)
			}
		}
		return nil
	}, run)
}

func serveCommand[A any](stream pb.Charly_RunServer, word string, check func(spec.Opaque) error, run func(context.Context, Command, A) error) error {
	call, err := ReceiveTerminalCall(stream)
	if err != nil {
		return err
	}
	if want := "subcommand:" + word; string(call.Header().Key) != want {
		return callerror.Errorf("invalid", "run: the call is for %q, and this command is %q", call.Header().Key, want)
	}
	c, arguments, err := readCommand[A](call.Input(), check)
	if err != nil {
		return callerror.Errorf("invalid", "%s: %v", word, err)
	}

	send, over := frameSender(stream)
	defer over()
	var end func()
	c.Stdin, c.Resize, end = call.received(true)
	defer end()
	c.Stdout, c.Stderr = chunkWriter{name: "stdout", send: send}, chunkWriter{name: "stderr", send: send}
	runErr := run(call.Context(), c, arguments)

	code := 0
	if runErr != nil {
		code = 1
		var exit *ExitCodeError
		if errors.As(runErr, &exit) && exit.Code != 0 {
			code = exit.Code
		}
		if exit == nil || exit.Err != nil {
			if _, err := fmt.Fprintln(c.Stderr, runErr); err != nil {
				return err
			}
		}
	}
	return send(map[string]any{"exit": map[string]any{"exit_status": code}})
}

// frameSender sends arms of #Stream from any number of goroutines, because a stream takes one message at a time.
// After over, a send fails: a stream takes nothing once its call has returned.
func frameSender(to interface {
	Send(*pb.TerminalFrame) error
}) (send func(any) error, over func()) {
	var mu sync.Mutex
	ended := false
	return func(v any) error {
			raw, err := json.Marshal(v)
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			if ended {
				return errCallOver
			}
			return to.Send(&pb.TerminalFrame{StreamJson: raw})
		}, func() {
			mu.Lock()
			defer mu.Unlock()
			ended = true
		}
}

// readCommand reads the request core sends under `#RunInput`, and the command's own `config` in it
// (D-PROTO-6).
func readCommand[A any](raw json.RawMessage, check func(spec.Opaque) error) (c Command, arguments A, err error) {
	var in spec.RunInput
	if err := climodel.DecodeReceivedJSON("#RunInput", raw, &in); err != nil {
		return c, arguments, err
	}
	if err := check(in.Config); err != nil {
		return c, arguments, err
	}
	config, err := json.Marshal(in.Config)
	if err != nil {
		return c, arguments, fmt.Errorf("#RunInput.config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(config))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&arguments); err != nil {
		return c, arguments, fmt.Errorf("#RunInput.config: %w", err)
	}
	return Command{Format: in.Format, Directory: string(in.Directory), RepoRoot: string(in.Repo_root)}, arguments, nil
}

// chunkWriter sends what is written to it as the chunks of one stream word.
type chunkWriter struct {
	name string
	send func(any) error
}

func (w chunkWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := w.send(map[string]any{"chunk": map[string]any{"stream": w.name, "data": p}}); err != nil {
		return 0, err
	}
	return len(p), nil
}
