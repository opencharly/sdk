package sdk

import (
	"context"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// statusCore is core for the `status` row alone.
type statusCore struct {
	pb.CharlyClient
	answer string
	err    error
	asked  []*pb.StatusInput
}

func (c *statusCore) Status(_ context.Context, in *pb.StatusInput, _ ...grpc.CallOption) (*pb.StatusOutput, error) {
	c.asked = append(c.asked, in)
	return &pb.StatusOutput{Status: []byte(c.answer)}, c.err
}

// TestStatusAsksForTheNodeAlone: the request is #NodeRequest under the key of the node's kind, and what core answers
// comes back whole.
func TestStatusAsksForTheNodeAlone(t *testing.T) {
	revision := "sha256:" + strings.Repeat("a", 64)
	core := &statusCore{answer: `{"state":"running","revision":"` + revision + `","message":"up"}`}
	status, err := NewInProcExecutor(core, "").Status(relayTestCtx(), "kind:pod", spec.NodeRequest{Identity: "web.db"})
	if want := (spec.StatusOutput{State: "running", Revision: spec.Digest(revision), Message: "up"}); err != nil || status != want {
		t.Errorf("%+v, error %v; want %+v", status, err, want)
	}
	if len(core.asked) != 1 || string(core.asked[0].GetStatus()) != `{"identity":"web.db"}` || relayKeyOf(t, core.asked[0].GetHeaderJson()) != "kind:pod" {
		t.Errorf("core was asked %v", core.asked)
	}
}

// TestStatusTakesNoOtherAnswer for a state, and passes on why core gives none.
func TestStatusTakesNoOtherAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		core statusCore
		want string
	}{
		"nothing":             {statusCore{}, "no valid JSON"},
		"no state":            {statusCore{answer: `{}`}, "state"},
		"an unknown state":    {statusCore{answer: `{"state":"up"}`}, "state"},
		"a field of its own":  {statusCore{answer: `{"state":"running","port":80}`}, "port"},
		"no node of the call": {statusCore{err: callerror.Errorf("not_found", "no node of the call")}, "not_found: no node of the call"},
	} {
		status, err := NewInProcExecutor(&c.core, "").Status(relayTestCtx(), "kind:pod", spec.NodeRequest{Identity: "web"})
		if err == nil || !strings.Contains(err.Error(), c.want) || status != (spec.StatusOutput{}) {
			t.Errorf("%s: %+v, error %v; want one with %q", name, status, err, c.want)
		}
	}
}

// TestACallerRequestNamesANodeUnderItsKind: core is asked nothing else by any method that starts one, and only for a
// call that is served. That is what the error says first, whatever else is wrong with the request.
func TestACallerRequestNamesANodeUnderItsKind(t *testing.T) {
	core := &statusCore{answer: `{"state":"running"}`}
	host := NewInProcExecutor(core, "")
	starts := map[string]func(ctx context.Context, key string, identity spec.Ref) error{
		"status": func(ctx context.Context, key string, identity spec.Ref) error {
			_, err := host.Status(ctx, key, spec.NodeRequest{Identity: identity})
			return err
		},
		"realize": func(ctx context.Context, key string, identity spec.Ref) error {
			_, err := host.Realize(ctx, key, spec.NodeRequest{Identity: identity}, nil)
			return err
		},
		"build": func(ctx context.Context, key string, identity spec.Ref) error {
			_, err := host.Build(ctx, key, spec.BuildRequest{Identity: identity, Form: "No Word"})
			return err
		},
		"transition": func(ctx context.Context, key string, identity spec.Ref) error {
			return host.Transition(ctx, key, spec.TransitionRequest{Identity: identity, To: "No Word"})
		},
	}
	for name, c := range map[string]struct {
		ctx      context.Context
		key      string
		identity spec.Ref
		want     string
	}{
		"the key of a driver": {relayTestCtx(), "driver:podman", "web", "call-header key"},
		"no key at all":       {relayTestCtx(), "pod", "web", "call-header key"},
		"no node":             {relayTestCtx(), "kind:pod", "", "identity"},
		"a path for a node":   {relayTestCtx(), "kind:pod", "/tmp/web", "identity"},
		"a call nobody made":  {t.Context(), "kind:pod", "web", "D-PROTO-12"},
	} {
		for method, start := range starts {
			if err := start(c.ctx, c.key, c.identity); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s with %s: %v, want an error with %q", method, name, err, c.want)
			}
		}
	}
	if len(core.asked) != 0 {
		t.Errorf("core was asked %v", core.asked)
	}
}
