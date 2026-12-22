package plugintest

import (
	"context"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Resolve asks the plugin for the value of a node of the kind, as core does. The text is the error of a
// call that failed, and empty when the plugin answered.
func Resolve(ctx context.Context, t testing.TB, plugin pb.CharlyClient, kind string, node spec.NodeInput) (spec.ResolveOutput, string) {
	t.Helper()
	if node.Reference == nil {
		node.Reference = map[string]spec.Resolved{}
	}
	out, err := plugin.Resolve(ctx, &pb.ResolveInput{Resolve: encode(t, node), HeaderJson: header("kind:" + kind)})
	return answer[spec.ResolveOutput](t, out.GetResolve(), callerror.Received(err, out.GetErrorJson()))
}

// Validate asks the plugin for the diagnostics of a node of the kind, as core does. The text is that of Resolve.
func Validate(ctx context.Context, t testing.TB, plugin pb.CharlyClient, kind string, node spec.ValidateInput) ([]spec.Diagnostic, string) {
	t.Helper()
	if node.Reference == nil {
		node.Reference = map[string]spec.Ref{}
	}
	if node.Node == nil {
		node.Node = map[string]spec.KindNode{}
	}
	if node.Stack == nil {
		node.Stack = map[string][]spec.Ref{}
	}
	if node.Repo_root == "" {
		node.Repo_root = "/"
	}
	out, err := plugin.Validate(ctx, &pb.ValidateInput{Validate: encode(t, node), HeaderJson: header("kind:" + kind)})
	seen, failed := answer[spec.ValidateOutput](t, out.GetValidate(), callerror.Received(err, out.GetErrorJson()))
	return seen.Diagnostic, failed
}
