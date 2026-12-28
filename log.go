package sdk

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"

	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// Log asks core for the log output of a deployment (D-ROLE-7): core asks the driver of the node, and what it streams
// goes to stdout and stderr as it arrives. With follow the call lasts until the log or ctx ends. key is the key of the
// node's kind (`kind:pod`): a caller never selects the driver.
func (e *Executor) Log(ctx context.Context, key string, in spec.LogRequest, stdout, stderr io.Writer) error {
	payload, hdr, err := callerRequest(ctx, "log", key, in.Identity, in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // ends the stream when a write fails
	stream, err := e.client.Log(ctx, &pb.LogInput{Log: payload, HeaderJson: hdr})
	if err != nil {
		return rowError("log", key, err)
	}
	var broken error
	reply, err := transport.StreamReply(stream, func(raw []byte) error {
		broken = writeChunk(raw, stdout, stderr)
		return broken
	})
	if broken != nil {
		return fmt.Errorf("sdk: log %s: %w", key, broken)
	}
	if err != nil {
		return rowError("log", key, err)
	}
	return readDone("log", key, reply)
}

// writeChunk writes the arm of a #Stream that carries output to the writer of its stream.
func writeChunk(raw []byte, stdout, stderr io.Writer) error {
	var arm spec.StreamWire
	if err := climodel.DecodeReceivedJSON("#Stream", raw, &arm); err != nil {
		return err
	}
	if arm.Chunk == nil {
		return fmt.Errorf("the driver sends what this call does not take: %s", raw)
	}
	var to io.Writer
	switch arm.Chunk.Stream {
	case "stdout":
		to = stdout
	case "stderr":
		to = stderr
	default:
		return fmt.Errorf("the driver sends what this call does not take: %s", raw)
	}
	data, err := base64.StdEncoding.DecodeString(string(arm.Chunk.Data))
	if err != nil {
		return fmt.Errorf("a chunk: %w", err)
	}
	_, err = to.Write(data)
	return err
}
