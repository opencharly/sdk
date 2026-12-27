// Command verb is the verb plugin the tests of the `check` row start as core does.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"net/http"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

//go:embed schema
var schema embed.FS

type server struct {
	*sdk.Meta
	*sdk.CheckRow
}

type probe struct{}

func (probe) Reserved() string { return "probe" }

// RunVerb runs the input's `command` in the check's venue and, when the input has a `port`, fetches
// that port of the venue.
func (probe) RunVerb(ctx context.Context, cc spec.CheckContext, step *spec.Step) spec.CheckOutput {
	var in struct {
		Command string
		Port    int
	}
	raw, err := json.Marshal(step.Input)
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil {
		return spec.CheckOutput{ExitStatus: 1, Stderr: err.Error()}
	}
	out, stderr, exit, err := cc.Exec().RunCapture(ctx, in.Command)
	if err != nil {
		return spec.CheckOutput{ExitStatus: 1, Stderr: err.Error()}
	}
	if in.Port != 0 {
		addr, err := cc.ResolveEndpoint(ctx, in.Port)
		if err != nil {
			return spec.CheckOutput{ExitStatus: 1, Stderr: err.Error()}
		}
		resp, err := cc.HTTPDo(ctx, spec.CheckHTTPRequest{Method: http.MethodGet, URL: "http://" + addr})
		if err != nil {
			return spec.CheckOutput{ExitStatus: 1, Stderr: err.Error()}
		}
		out += string(resp.Body)
	}
	return spec.CheckOutput{Stdout: out, Stderr: stderr, ExitStatus: exit}
}

func main() {
	d := spec.DescribeOutput{Module: "example.com/probe"}
	d.Method.Verb = map[string][]spec.Word{"probe": {"check"}}
	transport.Main(server{sdk.NewMeta(d), sdk.NewCheckRow(probe{}, schema, "schema")}, func([]string) int { return 2 })
}
