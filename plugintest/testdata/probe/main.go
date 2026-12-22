// Command probe is the plugin the tests of plugintest start.
package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

type server struct{ *sdk.Meta }

// Check answers with the names of the variables the process was started with.
func (server) Check(context.Context, *pb.CheckInput) (*pb.CheckOutput, error) {
	b, err := json.Marshal(os.Environ())
	return &pb.CheckOutput{Check: b}, err
}

func main() {
	d := spec.DescribeOutput{Module: "example.com/probe"}
	d.Method.Verb = map[string][]spec.Word{"probe": {"check"}}
	transport.Main(server{sdk.NewMeta(d)}, func([]string) int { return 2 })
}
