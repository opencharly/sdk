package sdk

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

var limitSchema = fstest.MapFS{"schema/limit.cue": {Data: []byte(`package schema

#DiskLimitCheck: {
	path!:   string
	unit?:   "byte" | "block"
	count?:  int & >=0
	present: *true | bool
}
`)}}

type diskLimit struct {
	Path    string `json:"path"`
	Unit    string `json:"unit"`
	Count   int64  `json:"count"`
	Present bool   `json:"present"`
}

// checkLimit sends one input to a server of the verb disk_limit.
func checkLimit(t *testing.T, server pb.CharlyServer, input string) (*pb.CheckOutput, error) {
	t.Helper()
	wire := `{"config":{"disk_limit":` + input + `},"venue":{"shell":{},"access":["exec"]},"phase":"deployment"}`
	return server.Check(context.Background(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:disk_limit")})
}

// An input the verb's definition refuses ends the call before the verb runs, and the error names the
// definition and the field.
func TestAVerbNeverSeesAnInputItsSchemaRefuses(t *testing.T) {
	server := NewVerbServer("example.com/disk-limit", limitSchema, "schema", "disk_limit", func(_ context.Context, _ *VerbCheck, in diskLimit) (spec.CheckOutput, error) {
		t.Errorf("the verb ran with %+v", in)
		return spec.CheckOutput{}, nil
	})
	for name, c := range map[string]struct{ input, field string }{
		"a field it does not have":  {`{"path":"/","bogus":1}`, "#DiskLimitCheck: bogus"},
		"a word outside its set":    {`{"path":"/","unit":"inch"}`, "#DiskLimitCheck: unit"},
		"a required field left out": {`{"unit":"byte"}`, "#DiskLimitCheck: path"},
		"a number out of its range": {`{"path":"/","count":-1}`, "#DiskLimitCheck: count"},
		"a fraction for a whole":    {`{"path":"/","count":1.0}`, "#DiskLimitCheck: count"},
		"null":                      {`null`, "#DiskLimitCheck"},
	} {
		out, err := checkLimit(t, server, c.input)
		if code, message := checkErrorCode(t, out, err); code != "invalid" || !strings.Contains(message, c.field) {
			t.Errorf("%s: %s %q, want invalid naming %s", name, code, message, c.field)
		}
	}
}

// Calls that run at once share the schema. Each gets its own input: a whole number stays exact, and a field
// left out has its default.
func TestAVerbGetsItsInputWholeInCallsThatRunAtOnce(t *testing.T) {
	server := NewVerbServer("example.com/disk-limit", limitSchema, "schema", "disk_limit", func(_ context.Context, _ *VerbCheck, in diskLimit) (spec.CheckOutput, error) {
		return spec.CheckOutput{Stdout: fmt.Sprint(in)}, nil
	})
	const exact = int64(1)<<53 + 1 // no float64 holds it
	var calls sync.WaitGroup
	for i := range int64(64) {
		calls.Go(func() {
			out, err := checkLimit(t, server, fmt.Sprintf(`{"path":"/%d","count":%d}`, i, exact+i))
			if want := fmt.Sprintf(`"{/%d  %d true}"`, i, exact+i); err != nil || !strings.Contains(string(out.GetCheck()), want) {
				t.Errorf("the verb observed %s, %v, want %s", out.GetCheck(), err, want)
			}
		})
	}
	calls.Wait()
}

// A plugin whose schema does not compose judges no input, so its verb never runs and the fault is the plugin's.
func TestAVerbWithABrokenSchemaNeverRuns(t *testing.T) {
	broken := fstest.MapFS{"schema/limit.cue": {Data: []byte("package schema\n\n#DiskLimitCheck: {path!: #Missing}\n")}}
	server := NewVerbServer("example.com/disk-limit", broken, "schema", "disk_limit", func(_ context.Context, _ *VerbCheck, in diskLimit) (spec.CheckOutput, error) {
		t.Errorf("the verb ran with %+v", in)
		return spec.CheckOutput{}, nil
	})
	out, err := checkLimit(t, server, `{"path":"/"}`)
	if code, message := checkErrorCode(t, out, err); code != "internal" || !strings.Contains(message, "#Missing") {
		t.Errorf("%s %q, want internal naming #Missing", code, message)
	}
}
