// Command verb is a check verb that runs the script it is given or finds an endpoint, for the tests of plugintest.
package main

import (
	"context"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

type input struct {
	Script   string
	Endpoint spec.Name
}

type server struct {
	*sdk.Meta
	*sdk.CheckRow
}

func main() {
	var d spec.DescribeOutput
	d.Module = "example.com/verb"
	d.Method.Verb = map[string][]spec.Word{"script": {"check"}}
	var s pb.CharlyServer = server{sdk.NewMeta(d), sdk.NewVerbRow("script", observe)}
	transport.Main(s, func([]string) int { return 2 })
}

func observe(ctx context.Context, check *sdk.VerbCheck, in input) (spec.CheckOutput, error) {
	if in.Endpoint != "" {
		ep, err := check.Endpoint(in.Endpoint)
		if err != nil {
			return spec.CheckOutput{Stdout: "no endpoint"}, nil // the check still ends with the error
		}
		address, err := check.Forward(ctx, ep.Host, ep.Port)
		if err != nil {
			return spec.CheckOutput{Stdout: "no address"}, nil
		}
		return spec.CheckOutput{Stdout: address + " in " + check.DialTimeout().String()}, nil
	}
	if in.Script == "" {
		return spec.CheckOutput{}, callerror.Errorf("not_found", "there is no script")
	}
	stdout, stderr, exit, err := check.Run(ctx, in.Script)
	return spec.CheckOutput{ExitStatus: exit, Stdout: stdout, Stderr: stderr}, err
}
