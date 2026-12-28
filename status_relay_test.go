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
		"nothing":            {statusCore{}, "no valid JSON"},
		"no state":           {statusCore{answer: `{}`}, "state"},
		"an unknown state":   {statusCore{answer: `{"state":"up"}`}, "state"},
		"a field of its own": {statusCore{answer: `{"state":"running","port":80}`}, "port"},
		"core denies it":     {statusCore{err: callerror.Errorf("denied", "no node of the call")}, "denied: no node of the call"},
	} {
		status, err := NewInProcExecutor(&c.core, "").Status(relayTestCtx(), "kind:pod", spec.NodeRequest{Identity: "web"})
		if err == nil || !strings.Contains(err.Error(), c.want) || status != (spec.StatusOutput{}) {
			t.Errorf("%s: %+v, error %v; want one with %q", name, status, err, c.want)
		}
	}
}

// TestACallerRequestNamesANodeUnderItsKind: core is not asked anything else, for any method that starts one.
func TestACallerRequestNamesANodeUnderItsKind(t *testing.T) {
	core := &statusCore{answer: `{"state":"running"}`}
	for _, c := range []struct {
		key      string
		identity spec.Ref
	}{{"driver:podman", "web"}, {"pod", "web"}, {"", "web"}, {"kind:pod", ""}, {"kind:pod", "kind:pod"}, {"kind:pod", "/tmp/web"}} {
		if status, err := NewInProcExecutor(core, "").Status(relayTestCtx(), c.key, spec.NodeRequest{Identity: c.identity}); err == nil {
			t.Errorf("%q of %q: %+v, want an error", c.key, c.identity, status)
		}
	}
	if len(core.asked) != 0 {
		t.Errorf("core was asked %v", core.asked)
	}
}
