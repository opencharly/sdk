package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Command is one call of a plugin's command: what the person typed after the word, where they typed
// it, and where the output of this call goes. A command uses these and never the process's own
// working directory or output: a built-in plugin shares its process with core and with every other
// call (D-CORE-4), a fetched one runs in a directory core chose (D-PROTO-16), and a plugin's stdout
// is not part of the protocol (D-PROTO-10).
type Command struct {
	Args      []string
	Directory string // a relative path in Args is relative to it
	RepoRoot  string // the root of the call's project; empty when the command runs outside one
	Stdout    io.Writer
	Stderr    io.Writer
}

// ServeCommand answers the `run` row of the key `subcommand:<word>`: it validates the call, runs the
// command, and streams its output and its exit status. An error of the command is written to stderr
// and is exit status 1, or the status an *ExitCodeError carries. The context holds the call header,
// so a request the command sends to core belongs to this call (D-PROTO-12).
func ServeCommand(stream pb.Charly_RunServer, word string, run func(context.Context, Command) error) error {
	call, err := ReceiveTerminalCall(stream)
	if err != nil {
		return err
	}
	if want := "subcommand:" + word; string(call.Header().Key) != want {
		return status.Errorf(codes.InvalidArgument, "run: the call is for %q, and this command is %q", call.Header().Key, want)
	}
	c, err := readCommand(call.Input())
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "%s: %v", word, err)
	}

	var mu sync.Mutex // a stream takes one message at a time, and a command may write from several goroutines
	send := func(v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		return stream.Send(&pb.TerminalFrame{StreamJson: raw})
	}
	c.Stdout, c.Stderr = chunkWriter{name: "stdout", send: send}, chunkWriter{name: "stderr", send: send}
	runErr := run(call.Context(), c)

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

// readCommand reads the request core sends, and validates it against `#RunInput` (D-PROTO-6). A field
// of the request it does not know is one a later contract added, and the command runs without it
// (D-PLUG-9). `config` is this command's own, so a field it does not know there is an error.
func readCommand(raw json.RawMessage) (Command, error) {
	var in spec.RunInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return Command{}, fmt.Errorf("#RunInput: %w", err)
	}
	if err := ValidateGenerated("#RunInput", in); err != nil {
		return Command{}, err
	}
	config, err := json.Marshal(in.Config)
	if err != nil {
		return Command{}, fmt.Errorf("#RunInput.config: %w", err)
	}
	var c struct {
		Args []string `json:"args"`
	}
	dec := json.NewDecoder(bytes.NewReader(config))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Command{}, fmt.Errorf("#RunInput.config: %w", err)
	}
	return Command{Args: c.Args, Directory: string(in.Directory), RepoRoot: string(in.Repo_root)}, nil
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
