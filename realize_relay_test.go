package sdk

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// realizeCore is core for the `realize` row alone: it sends the frames, and then ends the stream with end.
type realizeCore struct {
	pb.CharlyClient
	pb.Charly_RealizeClient
	ctx    context.Context
	asked  []*pb.RealizeInput
	frames []*pb.StreamFrame
	refuse error
	end    error
}

func (c *realizeCore) Realize(ctx context.Context, in *pb.RealizeInput, _ ...grpc.CallOption) (pb.Charly_RealizeClient, error) {
	c.ctx, c.asked = ctx, append(c.asked, in)
	return c, c.refuse
}

func (c *realizeCore) Recv() (*pb.StreamFrame, error) {
	if len(c.frames) == 0 {
		if c.end != nil {
			return nil, c.end
		}
		return nil, io.EOF
	}
	next := c.frames[0]
	c.frames = c.frames[1:]
	return next, nil
}

func armOf(arm string) *pb.StreamFrame      { return &pb.StreamFrame{StreamJson: []byte(arm)} }
func answerOf(reply string) *pb.StreamFrame { return &pb.StreamFrame{ReplyJson: []byte(reply)} }

const (
	aChunk = `{"chunk":{"stream":"stdout","data":"aGk="}}`
	aVenue = `{"venue":{"container":{"driver":"podman","name":"web"},"access":["exec"]}}`
)

// TestRealizeAsksForTheNodeAlone: the request is #NodeRequest under the key of the node's kind, each arm comes on its
// way, and the answer comes back whole, with the defaults of its schema. The call has ended when Realize returns.
func TestRealizeAsksForTheNodeAlone(t *testing.T) {
	core := &realizeCore{frames: []*pb.StreamFrame{armOf(aChunk), armOf(aChunk), answerOf(aVenue)}}
	var heard []spec.StreamWire
	out, err := NewInProcExecutor(core, "").Realize(relayTestCtx(), "kind:pod", spec.NodeRequest{Identity: "web.db"}, func(arm spec.StreamWire) error {
		heard = append(heard, arm)
		return nil
	})
	if want := (spec.VenueOutput{"container": map[string]any{"driver": "podman", "name": "web", "namespace": "default"}, "access": []any{"exec"}}); err != nil || !reflect.DeepEqual(out.Venue, want) || out.Volume != nil {
		t.Errorf("%+v, error %v; want the venue %+v", out, err, want)
	}
	if chunk := (spec.StreamWire{Chunk: &spec.StreamChunk{Stream: "stdout", Data: "aGk="}}); !reflect.DeepEqual(heard, []spec.StreamWire{chunk, chunk}) {
		t.Errorf("heard %+v", heard)
	}
	if len(core.asked) != 1 || string(core.asked[0].GetRealize()) != `{"identity":"web.db"}` || relayKeyOf(t, core.asked[0].GetHeaderJson()) != "kind:pod" {
		t.Errorf("core was asked %v", core.asked)
	}
	if core.ctx.Err() == nil {
		t.Error("the call goes on")
	}
}

// TestRealizeTakesNothingElse for an arm or an answer, and passes on why core gives none.
func TestRealizeTakesNothingElse(t *testing.T) {
	denied := callerror.Errorf("unmet", "the driver grants no device: tun")
	for name, c := range map[string]struct {
		core realizeCore
		want string
	}{
		"no answer":              {realizeCore{frames: []*pb.StreamFrame{armOf(aChunk)}}, "output"},
		"an answer of two kinds": {realizeCore{frames: []*pb.StreamFrame{answerOf(`{"venue":{"container":{"driver":"podman","name":"web"},"access":["exec"]},"volume":{"directory":"/x"}}`)}}, "the answer of core"},
		"an empty answer":        {realizeCore{frames: []*pb.StreamFrame{answerOf(`{}`)}}, "the answer of core"},
		"an arm of its own":      {realizeCore{frames: []*pb.StreamFrame{armOf(`{"progress":1}`), answerOf(aVenue)}}, "what core sends"},
		"an arm refused here":    {realizeCore{frames: []*pb.StreamFrame{armOf(aChunk), answerOf(aVenue)}}, "the terminal is gone"},
		"core refuses the call":  {realizeCore{refuse: denied}, "unmet: the driver grants no device: tun"},
		"the realization fails":  {realizeCore{end: denied}, "unmet: the driver grants no device: tun"},
	} {
		out, err := NewInProcExecutor(&c.core, "").Realize(relayTestCtx(), "kind:pod", spec.NodeRequest{Identity: "web"}, func(spec.StreamWire) error {
			if name == "an arm refused here" {
				return errors.New("the terminal is gone")
			}
			return nil
		})
		if err == nil || !strings.HasPrefix(err.Error(), "sdk: realize kind:pod: ") || !strings.Contains(err.Error(), c.want) || !reflect.DeepEqual(out, spec.RealizeOutput{}) {
			t.Errorf("%s: %+v, error %v; want one with %q", name, out, err, c.want)
		}
	}
}
