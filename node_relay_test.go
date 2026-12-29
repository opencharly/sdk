package sdk

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// nodeCore is core for the rows that are asked about a node and nothing else.
type nodeCore struct {
	pb.CharlyClient
	answer string
	err    error
	asked  []asked
}

type asked struct {
	method          string
	payload, header []byte
}

func (c *nodeCore) Status(_ context.Context, in *pb.StatusInput, _ ...grpc.CallOption) (*pb.StatusOutput, error) {
	c.asked = append(c.asked, asked{"status", in.GetStatus(), in.GetHeaderJson()})
	return &pb.StatusOutput{Status: []byte(c.answer)}, c.err
}

func (c *nodeCore) Venue(_ context.Context, in *pb.VenueInput, _ ...grpc.CallOption) (*pb.VenueOutput, error) {
	c.asked = append(c.asked, asked{"venue", in.GetVenue(), in.GetHeaderJson()})
	return &pb.VenueOutput{Venue: []byte(c.answer)}, c.err
}

func (c *nodeCore) Migrate(_ context.Context, in *pb.MigrateInput, _ ...grpc.CallOption) (*pb.MigrateOutput, error) {
	c.asked = append(c.asked, asked{"migrate", in.GetMigrate(), in.GetHeaderJson()})
	return &pb.MigrateOutput{Migrate: []byte(c.answer)}, c.err
}

var revision = "sha256:" + strings.Repeat("a", 64)

// nodeMethods are the methods that name nothing but a node, with an answer of core to each and answers that are none.
var nodeMethods = map[string]struct {
	ask    func(host *Executor, ctx context.Context, key string, identity spec.Ref) (any, error)
	answer string
	want   any
	none   map[string]string // what is no answer, and a word of the error
}{
	"status": {
		func(host *Executor, ctx context.Context, key string, identity spec.Ref) (any, error) {
			return host.Status(ctx, key, spec.NodeRequest{Identity: identity})
		},
		`{"state":"running","revision":"` + revision + `","message":"up"}`,
		spec.StatusOutput{State: "running", Revision: spec.Digest(revision), Message: "up"},
		map[string]string{"": "no valid JSON", `{}`: "state", `{"state":"up"}`: "state", `{"state":"running","port":80}`: "port"},
	},
	"venue": {
		func(host *Executor, ctx context.Context, key string, identity spec.Ref) (any, error) {
			return host.Venue(ctx, key, spec.NodeRequest{Identity: identity})
		},
		`{"ssh":{"host":"10.0.0.2","port":22},"access":["exec"]}`,
		spec.VenueOutput{"ssh": map[string]any{"host": "10.0.0.2", "port": int64(22)}, "access": []any{"exec"}},
		map[string]string{"": "no valid JSON", `{"access":"exec"}`: "access"},
	},
	"migrate": {
		func(host *Executor, ctx context.Context, key string, identity spec.Ref) (any, error) {
			return host.Migrate(ctx, key, spec.NodeRequest{Identity: identity})
		},
		`{"body":{"port":[80]},"change":["ports is port now"],"absorb":["sign"]}`,
		spec.MigrateOutput{Body: spec.Opaque{"port": []any{int64(80)}}, Change: []spec.Text{"ports is port now"}, Absorb: []spec.Ref{"sign"}},
		map[string]string{"": "no valid JSON", `{"change":[]}`: "body", `{"body":{},"file":"charly.yml"}`: "file"},
	},
}

// TestARequestAboutANodeNamesTheNodeAlone: core derives the rest (D-ROLE-10), and what it answers comes back whole.
func TestARequestAboutANodeNamesTheNodeAlone(t *testing.T) {
	for method, c := range nodeMethods {
		core := &nodeCore{answer: c.answer}
		got, err := c.ask(NewInProcExecutor(core, ""), relayTestCtx(), "kind:pod", "web.db")
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, error %v; want %+v", method, got, err, c.want)
		}
		if len(core.asked) != 1 || core.asked[0].method != method || string(core.asked[0].payload) != `{"identity":"web.db"}` ||
			relayKeyOf(t, core.asked[0].header) != "kind:pod" {
			t.Errorf("%s: core was asked %s", method, core.asked)
		}
	}
}

// TestARequestAboutANodeTakesNoOtherAnswer than the method's, and passes on why core gives none.
func TestARequestAboutANodeTakesNoOtherAnswer(t *testing.T) {
	for method, c := range nodeMethods {
		refused := func(core *nodeCore, want string) {
			got, err := c.ask(NewInProcExecutor(core, ""), relayTestCtx(), "kind:pod", "web")
			if err == nil || !strings.Contains(err.Error(), want) || !reflect.ValueOf(got).IsZero() {
				t.Errorf("%s answered with %q: %+v, error %v; want one with %q", method, core.answer, got, err, want)
			}
		}
		for answer, want := range c.none {
			refused(&nodeCore{answer: answer}, want)
		}
		refused(&nodeCore{err: callerror.Errorf("not_found", "no node of the call")}, "not_found: no node of the call")
	}
}

// TestACallerRequestNamesANodeUnderItsKind: core is asked nothing else by any method that starts one, and only for a
// call that is served. That is what the error says first, whatever else is wrong with the request.
func TestACallerRequestNamesANodeUnderItsKind(t *testing.T) {
	core := &nodeCore{}
	host := NewInProcExecutor(core, "")
	starts := map[string]func(ctx context.Context, key string, identity spec.Ref) error{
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
	for method, c := range nodeMethods {
		starts[method] = func(ctx context.Context, key string, identity spec.Ref) error {
			_, err := c.ask(host, ctx, key, identity)
			return err
		}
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
		t.Errorf("core was asked %s", core.asked)
	}
}
