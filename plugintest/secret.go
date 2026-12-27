package plugintest

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// ReadSecret asks the plugin for the value of a secret of its driver, as core does (D-SEC-1). The text is the
// error of a call that failed, code first, and empty when the driver answered.
func ReadSecret(ctx context.Context, t testing.TB, plugin pb.CharlyClient, driver, name string) ([]byte, string) {
	t.Helper()
	out, err := plugin.Read(ctx, &pb.ReadInput{Read: encode(t, spec.SecretKey{Name: spec.Name(name)}), HeaderJson: header("driver:" + driver)})
	seen, failed := answer[spec.SecretValue](t, out.GetRead(), callerror.Received(err, out.GetErrorJson()))
	value, err := base64.StdEncoding.DecodeString(string(seen.Value))
	if err != nil {
		t.Fatalf("the value of %q is not Base64", name)
	}
	return value, failed
}

// WriteSecret asks the plugin to store the value of a secret with its driver, as core does.
func WriteSecret(ctx context.Context, t testing.TB, plugin pb.CharlyClient, driver, name string, value []byte) string {
	t.Helper()
	in := spec.SecretWrite{Name: spec.Name(name), Value: spec.Base64(base64.StdEncoding.EncodeToString(value))}
	out, err := plugin.Write(ctx, &pb.WriteInput{Write: encode(t, in), HeaderJson: header("driver:" + driver)})
	_, failed := answer[spec.Done](t, out.GetWrite(), callerror.Received(err, out.GetErrorJson()))
	return failed
}

// SecretNames asks the plugin for the names of the secrets its driver keeps for charly (D-PROTO-20).
func SecretNames(ctx context.Context, t testing.TB, plugin pb.CharlyClient, driver string) ([]spec.Name, string) {
	t.Helper()
	out, err := plugin.Enumerate(ctx, &pb.EnumerateInput{Enumerate: []byte("{}"), HeaderJson: header("driver:" + driver)})
	seen, failed := answer[spec.NameList](t, out.GetEnumerate(), callerror.Received(err, out.GetErrorJson()))
	return seen.Name, failed
}

// EraseSecret asks the plugin to remove a secret of its driver, as core does.
func EraseSecret(ctx context.Context, t testing.TB, plugin pb.CharlyClient, driver, name string) string {
	t.Helper()
	out, err := plugin.Erase(ctx, &pb.EraseInput{Erase: encode(t, spec.SecretKey{Name: spec.Name(name)}), HeaderJson: header("driver:" + driver)})
	_, failed := answer[spec.Done](t, out.GetErase(), callerror.Received(err, out.GetErrorJson()))
	return failed
}
