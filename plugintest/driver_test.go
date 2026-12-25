package plugintest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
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
	if got := d.Method.Driver["box"]; len(d.Method.Driver) != 1 || len(got) != 3 || got[0] != "transition" || got[1] != "status" || got[2] != "admit" {
		t.Errorf("describe names %v", d.Method.Driver)
	}
	const node = `{"identity":"web","body":{"state":"running"},"reference":{}}`
	key := "driver:box"
	status := func(key, in string) (string, error) {
		o, err := plugin.Status(t.Context(), &pb.StatusInput{Status: []byte(in), HeaderJson: header(key)})
		return string(o.GetStatus()) + o.GetCallId(), callerror.Received(err, o.GetErrorJson())
	}
	for name, c := range map[string]struct {
		call func() (string, error)
		want string
		fail []string
	}{
		"an answer with the id of its call": {func() (string, error) { return status(key, node) }, `{"state":"running"}` + strings.Repeat("0", 32), nil},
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
