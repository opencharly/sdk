package sdk

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/sdk/plugintest"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// A verb in a process of its own has two sockets and an empty environment, so core runs its command
// and reaches its port.
func TestAVerbInItsOwnProcessAsksCore(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "pong") }))
	t.Cleanup(web.Close)
	_, port, err := net.SplitHostPort(web.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	h := &venueHost{forward: map[string]string{"127.0.0.1:8443": "127.0.0.1:" + port}}
	plugin := plugintest.Start(t, "./testdata/verb", h)

	wire := `{"config":{"probe":{"command":"echo from the venue","port":8443}},"venue":{"shell":{},"access":["exec","forward"]},"phase":"deployment"}`
	out, err := plugin.Check(t.Context(), &pb.CheckInput{Check: []byte(wire), HeaderJson: probeHeader(t, "verb:probe")})
	if err != nil || len(out.GetErrorJson()) != 0 {
		t.Fatalf("check: %v %s", err, out.GetErrorJson())
	}
	var got spec.CheckOutput
	if err := json.Unmarshal(out.GetCheck(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ExitStatus != 0 || strings.TrimSpace(got.Stdout) != "from the venue\npong" {
		t.Errorf("the verb observed %+v", got)
	}
	want := []string{`exec {"command":["sh","-c","echo from the venue"]}`, `forward {"host":"127.0.0.1","port":8443}`}
	if asks := h.asked(); !slices.Equal(asks, want) {
		t.Errorf("the verb asked core %q, want %q", asks, want)
	}
}
