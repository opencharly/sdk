// Command kind is a plugin of two kinds, one of them with a rule, for the tests of plugintest.
package main

import (
	"context"
	"embed"
	"slices"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

//go:embed schema cue.mod
var schema embed.FS

type server struct {
	*sdk.Meta
	*sdk.KindRow
}

func main() {
	kinds := sdk.NewKindRow(schema, "schema", map[string]sdk.KindRules{"local_setup": rules, "plain": nil})
	d := spec.DescribeOutput{Module: "example.com/kind"}
	d.Method.Kind = kinds.Method()
	var s pb.CharlyServer = server{sdk.NewMeta(d), kinds}
	transport.Main(s, func([]string) int { return 2 })
}

// rules answers a message for each word of the description that is "bad" or "worse".
func rules(_ context.Context, node spec.ValidateInput) ([]string, error) {
	words := strings.Fields(node.Body["description"].(string))
	if slices.Contains(words, "unreadable") {
		return nil, callerror.Errorf("not_found", "there is no file")
	}
	return slices.DeleteFunc(words, func(w string) bool { return w != "bad" && w != "worse" }), nil
}
