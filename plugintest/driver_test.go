package plugintest

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

func TestADriverServesOnlyTheMethodsItHas(t *testing.T) {
	plugin := Start(t, "./testdata/driver", nil)
	out, err := plugin.Describe(t.Context(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	var d spec.DescribeOutput
	if err := json.Unmarshal(out.GetDescribe(), &d); err != nil {
		t.Fatal(err)
	}
	if got := d.Method.Driver["box"]; len(d.Method.Driver) != 1 || !slices.Equal(got, []spec.Word{"transition", "status", "admit", "realize", "log", "copy", "console"}) {
		t.Errorf("describe names %v", d.Method.Driver)
	}
	const node = `{"identity":"web","body":{"state":"running"},"reference":{}}`
	key := "driver:box"
	status := func(key, in string) (string, error) {
		o, err := plugin.Status(t.Context(), &pb.StatusInput{Status: []byte(in), HeaderJson: header(key)})
		return string(o.GetStatus()), callerror.Received(err, o.GetErrorJson())
	}
	for name, c := range map[string]struct {
		call func() (string, error)
		want string
		fail []string
	}{
		"an answer":                         {func() (string, error) { return status(key, node) }, `{"state":"running"}`, nil},
		"another driver":                    {func() (string, error) { return status("driver:other", node) }, "", []string{"invalid", "driver:other", "web"}},
		"the key of a kind":                 {func() (string, error) { return status("kind:box", node) }, "", []string{"invalid", "kind:box"}},
		"an input that is not the method's": {func() (string, error) { return status(key, `{"identity":"web"}`) }, "", []string{"invalid", "body"}},
		"an answer DESIGN does not have":    {func() (string, error) { return status(key, strings.Replace(node, "running", "asleep", 1)) }, "", []string{"internal", "driver:box", "state", "web"}},
		"no header": {func() (string, error) {
			_, err := plugin.Status(t.Context(), &pb.StatusInput{Status: []byte(node)})
			return "", callerror.Received(err, nil)
		}, "", []string{"invalid"}},
		"the error of the driver": {func() (string, error) {
			_, err := plugin.Transition(t.Context(), &pb.TransitionInput{Transition: []byte(node[:len(node)-1] + `,"to":"stopped"}`), HeaderJson: header(key)})
			return "", callerror.Received(err, nil)
		}, "", []string{"unavailable", "the box cannot stop", "web"}},
		"a transition": {func() (string, error) {
			o, err := plugin.Transition(t.Context(), &pb.TransitionInput{Transition: []byte(node[:len(node)-1] + `,"to":"absent"}`), HeaderJson: header(key)})
			return string(o.GetTransition()), callerror.Received(err, o.GetErrorJson())
		}, `{}`, nil},
		"a method it does not have": {func() (string, error) {
			_, err := plugin.Venue(t.Context(), &pb.VenueInput{Venue: []byte(node), HeaderJson: header(key)})
			return "", callerror.Received(err, nil)
		}, "", []string{"invalid", "does not serve"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := c.call()
			if (err != nil) != (c.fail != nil) || got != c.want && c.fail == nil {
				t.Fatalf("got %q, %v", got, err)
			}
			said := ""
			if err != nil {
				raw, _ := json.Marshal(err)
				said = err.Error() + string(raw)
			}
			for _, part := range c.fail {
				if !strings.Contains(said, part) {
					t.Errorf("%q lacks %q", said, part)
				}
			}
		})
	}
}

// TestALongMethodEndsWithItsAnswer reads each call as core does (D-PROTO-10).
func TestALongMethodEndsWithItsAnswer(t *testing.T) {
	plugin := Start(t, "./testdata/driver", nil)
	const place = `{"volume":{"directory":"/srv/box"}}`
	for do, c := range map[string]struct {
		arms int // how many come before the answer, or -1 where that differs from run to run
		want string
		fail []string
	}{
		"start":            {2, place, nil},
		"say much at once": {100, place, nil},
		"talk on":          {-1, place, nil},
		"fail":             {1, "", []string{"unavailable", "the box cannot start", "web"}},
		"answer nothing":   {0, "", []string{"internal", "the answer of driver:box", "web"}},
		"a wrong arm":      {0, "", []string{"internal", "driver:box sends no arm of #Stream", "web"}},
	} {
		t.Run(do, func(t *testing.T) {
			in := `{"identity":"web","body":{"do":"` + do + `"},"reference":{},"binding":[]}`
			stream, err := plugin.Realize(t.Context(), &pb.RealizeInput{Realize: []byte(in), HeaderJson: header("driver:box")})
			if err != nil {
				t.Fatal(err)
			}
			arms := 0
			reply, err := transport.StreamReply(stream, func([]byte) error { arms++; return nil })
			said := ""
			if err = callerror.Received(err, nil); err != nil {
				raw, _ := json.Marshal(err)
				said = err.Error() + string(raw)
			}
			if string(reply) != c.want || (err != nil) != (c.fail != nil) || c.arms >= 0 && arms != c.arms {
				t.Fatalf("%d arms, then %q, %v", arms, reply, err)
			}
			for _, part := range c.fail {
				if !strings.Contains(said, part) {
					t.Errorf("%q lacks %q", said, part)
				}
			}
		})
	}
	stream, err := plugin.Log(t.Context(), &pb.LogInput{Log: []byte(`{"identity":"web","body":{},"reference":{},"follow":false}`), HeaderJson: header("driver:box")})
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := transport.StreamReply(stream, func([]byte) error { return nil }); err != nil || string(reply) != `{}` {
		t.Errorf("a log answers %q, %v", reply, err)
	}
	capture, err := plugin.Capture(t.Context(), &pb.CaptureInput{Capture: []byte(`{"identity":"web","body":{},"reference":{}}`), HeaderJson: header("driver:box")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.StreamReply(capture, func([]byte) error { return nil }); err == nil || !strings.Contains(err.Error(), "does not serve") {
		t.Errorf("a method it does not have ends with %v", err)
	}
}
