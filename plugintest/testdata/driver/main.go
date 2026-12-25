// Command driver serves the driver `box` with three methods.
package main

import (
	"context"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

func main() {
	transport.Main(sdk.NewDriverServer("example.com/driver", "box", sdk.DriverMethods{
		Transition: func(_ context.Context, in spec.TransitionInput) error {
			if in.To == "stopped" {
				return callerror.Errorf("unavailable", "the box cannot stop")
			}
			return nil
		},
		Status: func(_ context.Context, in spec.NodeInput) (spec.StatusOutput, error) {
			state, _ := in.Body["state"].(string)
			return spec.StatusOutput{State: state}, nil
		},
		Admit: func(_ context.Context, in spec.AdmitInput) (spec.AdmitOutput, error) {
			return spec.AdmitOutput{Revision: "sha256:0000000000000000000000000000000000000000000000000000000000000000", Diagnostic: []spec.Diagnostic{}}, nil
		},
	}), func([]string) int { return 2 })
}
