package plugintest

import (
	"context"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Bind asks the plugin for the binding of one need or use of its capability type, as core does. The text is
// the error of a call that failed, and empty when the plugin answered.
func Bind(ctx context.Context, t testing.TB, plugin pb.CharlyClient, pairing spec.BindInput) (spec.Binding, string) {
	t.Helper()
	if pairing.Need.Config == nil {
		pairing.Need.Config = spec.Opaque{}
	}
	out, err := plugin.Bind(ctx, &pb.BindInput{Bind: encode(t, pairing), HeaderJson: header("type:" + string(pairing.Need.Type))})
	seen, failed := answer[spec.BindOutput](t, out.GetBind(), callerror.Received(err, out.GetErrorJson()))
	return seen.Binding, failed
}
