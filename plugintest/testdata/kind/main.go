// Command kind is a plugin of three kinds, one of them a deployment kind, for the tests of plugintest.
package main

import (
	"context"
	"embed"
	"slices"
	"strings"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

//go:embed schema cue.mod
var schema embed.FS

func main() {
	rules := map[string]sdk.KindRules{"local_setup": badWords, "plain": nil, "far_host": badWords}
	transport.Main(sdk.NewKindServer("example.com/kind", schema, "schema", rules), func([]string) int { return 2 })
}

// badWords answers a message for each word of the description that is "bad" or "worse".
func badWords(_ context.Context, node spec.ValidateInput) ([]string, error) {
	words := strings.Fields(node.Body["description"].(string))
	if slices.Contains(words, "unreadable") {
		return nil, callerror.Errorf("not_found", "there is no file")
	}
	return slices.DeleteFunc(words, func(w string) bool { return w != "bad" && w != "worse" }), nil
}
