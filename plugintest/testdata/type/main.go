// Command type is a plugin of one capability type whose binding carries a value, for the tests of plugintest.
package main

import (
	"context"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

func main() {
	transport.Main(sdk.NewTypeServer("example.com/type", "door", open), func([]string) int { return 2 })
}

func open(_ context.Context, in spec.BindInput) (spec.Opaque, error) {
	if in.Need.Name == "closed" {
		return nil, callerror.Errorf("not_found", "there is no such door")
	}
	return spec.Opaque{"color": in.Need.Config["color"], "by": in.Provide.Node}, nil
}
