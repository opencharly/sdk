// Command verb is a check verb that runs the script it is given, finds an endpoint or names the operating system, for the tests of plugintest.
package main

import (
	"context"
	"embed"
	"fmt"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

//go:embed schema
var schema embed.FS

type input struct {
	Script   string
	Endpoint spec.Name
	OS       bool
}

func main() {
	transport.Main(sdk.NewVerbServer("example.com/verb", schema, "schema", "script", observe), func([]string) int { return 2 })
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
	if in.OS {
		return spec.CheckOutput{Stdout: fmt.Sprint(check.OS())}, nil
	}
	if in.Script == "" {
		return spec.CheckOutput{}, callerror.Errorf("not_found", "there is no script")
	}
	stdout, stderr, exit, err := check.Run(ctx, in.Script)
	return spec.CheckOutput{ExitStatus: exit, Stdout: stdout, Stderr: stderr}, err
}
