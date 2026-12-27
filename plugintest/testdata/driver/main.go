// Command driver serves the driver `box` with five methods.
package main

import (
	"context"
	"errors"
	"sync"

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
		Realize: func(_ context.Context, in spec.RealizeInput, arm sdk.Arm) (spec.RealizeOutput, error) {
			say := func(stream, text string) error {
				return arm(spec.StreamWire{Chunk: &spec.StreamChunk{Stream: stream, Data: spec.Base64(text)}})
			}
			switch in.Body["do"] {
			case "fail":
				return spec.RealizeOutput{}, errors.Join(say("stdout", "b25l"), callerror.Errorf("unavailable", "the box cannot start"))
			case "answer nothing":
				return spec.RealizeOutput{}, nil
			case "a wrong arm":
				return spec.RealizeOutput{}, say("stdlog", "b25l")
			case "say much at once":
				var all sync.WaitGroup
				for range 50 {
					all.Go(func() { _ = say("stdout", "b25l"); _ = say("stderr", "dHdv") })
				}
				all.Wait()
			case "talk on":
				go func() {
					for say("stdout", "b25l") == nil {
					}
				}()
			default:
				if err := errors.Join(say("stdout", "b25l"), say("stderr", "dHdv")); err != nil {
					return spec.RealizeOutput{}, err
				}
			}
			return spec.RealizeOutput{Volume: &spec.VolumePlace{Directory: "/srv/box"}}, nil
		},
		Log: func(context.Context, spec.LogInput, sdk.Arm) error { return nil },
	}), func([]string) int { return 2 })
}
