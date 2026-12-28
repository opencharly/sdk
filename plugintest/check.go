package plugintest

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Venue is core for a verb under test. It serves `exec` and `forward` as core does for the venue of a
// check, with this machine's shell as the venue, and keeps each request to run something.
type Venue struct {
	pb.UnimplementedCharlyServer
	refuse string
	asked  chan spec.ExecInput
	port   sync.Map // of an address in the venue: the address that reaches it
}

// NewVenue is a venue that runs what it is asked to. With a refusal it runs nothing and answers
// `invalid` with that text, as core does for a venue without the access (D-VENUE-5).
func NewVenue(refusal string) *Venue {
	return &Venue{refuse: refusal, asked: make(chan spec.ExecInput, 64)}
}

// Listen says which address reaches this one of the venue, such as `127.0.0.53:53`, so that a test needs
// no such port itself. Any other address of the venue is reached as it is.
func (v *Venue) Listen(inVenue, address string) { v.port.Store(inVenue, address) }

// Forward answers the address that reaches the port the request names.
func (v *Venue) Forward(_ context.Context, request *pb.ForwardInput) (*pb.ForwardOutput, error) {
	var in spec.ForwardInput
	if err := json.Unmarshal(request.GetForward(), &in); err != nil {
		return nil, callerror.Errorf("invalid", "%s", err)
	}
	if v.refuse != "" {
		return nil, callerror.Errorf("invalid", "%s", v.refuse)
	}
	address := net.JoinHostPort(cmp.Or(string(in.Host), "127.0.0.1"), strconv.Itoa(int(in.Port)))
	if other, ok := v.port.Load(address); ok {
		address = other.(string)
	}
	out, err := json.Marshal(spec.ForwardOutput{Address: spec.Address(address)})
	return &pb.ForwardOutput{Forward: out}, err
}

// Asked returns the requests since the last call, in their order.
func (v *Venue) Asked() []spec.ExecInput {
	var all []spec.ExecInput
	for {
		select {
		case in := <-v.asked:
			all = append(all, in)
		default:
			return all
		}
	}
}

// Exec runs the shell command of the request and streams its output and exit status.
func (v *Venue) Exec(stream pb.Charly_ExecServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	var in spec.ExecInput
	if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
		return callerror.Errorf("invalid", "%s", err)
	}
	v.asked <- in
	if len(in.Command) != 3 || in.Command[0] != "sh" || in.Command[1] != "-c" {
		return callerror.Errorf("invalid", "the command is %q, want sh -c and one script", in.Command)
	}
	if v.refuse != "" {
		return callerror.Errorf("invalid", "%s", v.refuse)
	}
	stdout, stderr, exit, err := exec.ShellExecutor{}.RunCapture(stream.Context(), string(in.Command[2]))
	if err != nil {
		return err
	}
	for _, out := range [][2]string{{"stdout", stdout}, {"stderr", stderr}} {
		chunk := fmt.Appendf(nil, `{"chunk":{"stream":%q,"data":%q}}`, out[0], base64.StdEncoding.EncodeToString([]byte(out[1])))
		if err := stream.Send(&pb.TerminalFrame{StreamJson: chunk}); err != nil {
			return err
		}
	}
	return stream.Send(&pb.TerminalFrame{StreamJson: fmt.Appendf(nil, `{"exit":{"exit_status":%d}}`, exit)})
}

// Check asks the plugin for one check of the verb, as core does (D-VERB-9): input is what the check
// writes under the verb's word, and with holds further fields of `#CheckInput`, such as `run_as`. The
// text is the error of a call that failed, code first, and empty when the verb answered.
func Check(ctx context.Context, t testing.TB, plugin pb.CharlyClient, verb string, input any, with map[string]any) (spec.CheckOutput, string) {
	t.Helper()
	request := map[string]any{
		"config":       map[string]any{verb: input},
		"venue":        map[string]any{"shell": map[string]any{}, "access": []string{"exec", "forward"}},
		"phase":        "deployment",
		"dial_timeout": "3s",
	}
	for field, value := range with {
		request[field] = value
	}
	out, err := plugin.Check(ctx, &pb.CheckInput{Check: encode(t, request), HeaderJson: header("verb:" + verb)})
	return answer[spec.CheckOutput](t, out.GetCheck(), callerror.Received(err, out.GetErrorJson()))
}

// header is the header core sends with a call for this key.
func header(key string) []byte {
	return fmt.Appendf(nil, `{"call_id":%q,"key":%q,"project":"sha256:%s","deadline":"60s"}`, strings.Repeat("0", 32), key, strings.Repeat("a", 64))
}

func encode(t testing.TB, request any) []byte {
	t.Helper()
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// answer is what a call answered, or the text of the error it ended with.
func answer[T any](t testing.TB, reply []byte, failed error) (seen T, failure string) {
	t.Helper()
	if failed != nil {
		return seen, failed.Error()
	}
	if err := json.Unmarshal(reply, &seen); err != nil {
		t.Fatalf("the answer %s: %v", reply, err)
	}
	return seen, ""
}
