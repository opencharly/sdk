package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// CommandIO is what a command that a plugin starts reads and writes. Without a Stdin it reads nothing; what it writes to a
// nil writer is dropped. Without a Resize it has no terminal. With one, its first size goes out before any input
// (D-PROTO-26), and no input goes out before that. Closing it without a size says that there is no terminal, so a command
// can hand on the Resize it has itself.
type CommandIO struct {
	Stdin          io.Reader
	Resize         <-chan spec.StreamResize
	Stdout, Stderr io.Writer
}

// RunCommand starts one of charly's commands, as an entry of the store `command` names it (D-PROTO-25): key is
// `subcommand:<word>`, with the namespace of a word that has one, and `config` holds the arguments by name, under the path
// of a word with several commands. A status that is not 0 is an *ExitCodeError. The command has the rights of its own
// plugin, and ends with ctx.
func (e *Executor) RunCommand(ctx context.Context, key string, in spec.RunInput, stdio CommandIO) error {
	payload, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("sdk: run %s: marshal input: %w", key, err)
	}
	header, err := relayHeader(ctx, key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil) // a frame that is refused ends the command too
	stream, err := e.client.Run(ctx)
	if err != nil {
		return rowError("run", key, err)
	}
	made, _ := CallHeaderFromContext(ctx)
	if err := stream.Send(&pb.TerminalFrame{InputJson: payload, HeaderJson: header, CallId: string(made.CallID)}); err != nil && !errors.Is(err, io.EOF) {
		return rowError("run", key, err)
	}
	go func() {
		if announceTerminal(ctx, stream, stdio.Resize) == nil { // it fails only when the call is over
			sendInput(ctx, stream, Terminal{Input: stdio.Stdin, Resize: stdio.Resize}, cancel)
		}
	}()
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("sdk: run %s: the stream ended without an exit status", key)
		}
		if err != nil {
			if ctx.Err() != nil {
				err = context.Cause(ctx)
			}
			return rowError("run", key, err)
		}
		m, err := readArm(frame)
		if err != nil {
			return fmt.Errorf("sdk: run %s: %w", key, err)
		}
		switch {
		case m.Exit != nil && m.Exit.Exit_status != 0:
			return &ExitCodeError{Code: int(m.Exit.Exit_status), Err: fmt.Errorf("%s ended with status %d", key, m.Exit.Exit_status)}
		case m.Exit != nil:
			return nil
		case m.Chunk != nil:
			if err := stdio.write(m.Chunk); err != nil {
				return fmt.Errorf("sdk: run %s: %w", key, err)
			}
		}
	}
}

// announceTerminal sends the first message of a command: the first of sizes, or an empty chunk of input where there is
// none, and so no terminal (D-PROTO-26).
func announceTerminal(ctx context.Context, stream pb.Charly_RunClient, sizes <-chan spec.StreamResize) error {
	first := spec.StreamWire{Chunk: &spec.StreamChunk{Stream: "stdin"}}
	if sizes != nil {
		select {
		case size, ok := <-sizes:
			if ok {
				first = spec.StreamWire{Resize: &size}
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return sendArm(stream, first)
}

// write writes a chunk of the output where it belongs.
func (o CommandIO) write(chunk *spec.StreamChunk) error {
	data, err := base64.StdEncoding.DecodeString(string(chunk.Data))
	if err != nil {
		return callerror.Errorf("invalid", "#StreamChunk.data: %v", err)
	}
	to := o.Stdout
	if chunk.Stream == "stderr" {
		to = o.Stderr
	}
	if to == nil {
		return nil
	}
	_, err = to.Write(data)
	return err
}
