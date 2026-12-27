package plugintest_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/opencharly/sdk/plugintest"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

func TestAPluginDescribesTheMethodsItServes(t *testing.T) {
	for name, want := range map[string]string{
		"verb": `{"module":"example.com/verb","method":{"verb":{"script":["check"]}}}`,
		"type": `{"module":"example.com/type","method":{"type":{"door":["bind"]}}}`,
		"kind": `{"module":"example.com/kind","method":{"kind":{"far_host":["resolve","validate"],"local_setup":["resolve","validate"],"plain":["resolve"]}}}`,
	} {
		d, err := plugintest.Start(t, "./testdata/"+name, nil).Describe(t.Context(), &pb.Empty{})
		if err != nil {
			t.Fatal(err)
		}
		if got := string(d.GetDescribe()); got != want {
			t.Errorf("describe answered %s, want %s", got, want)
		}
	}
}

func TestAKindWithoutRulesCannotBeValidated(t *testing.T) {
	plugin := plugintest.Start(t, "./testdata/kind", nil)
	if seen, failed := plugintest.Validate(t.Context(), t, plugin, "plain", spec.ValidateInput{Identity: "n", Body: spec.Opaque{"description": "d"}}); !strings.HasPrefix(failed, "n: invalid: ") {
		t.Errorf("a kind without rules: answered %+v, error %q", seen, failed)
	}
}

func TestAKindResolvesToItsBody(t *testing.T) {
	plugin := plugintest.Start(t, "./testdata/kind", nil)
	resolve := func(kind string, body spec.Opaque) (spec.ResolveOutput, string) {
		return plugintest.Resolve(t.Context(), t, plugin, kind, spec.NodeInput{Identity: "n", Body: body})
	}
	first, failed := resolve("plain", spec.Opaque{"description": "d"})
	if value, err := json.Marshal(first.Value); failed != "" || err != nil || string(value) != `{"description":"d"}` {
		t.Errorf("the value is %s (%v), error %q", value, err, failed)
	}
	if again, _ := resolve("plain", spec.Opaque{"description": "d"}); first.Digest == "" || again.Digest != first.Digest {
		t.Errorf("one body has the digests %q and %q", first.Digest, again.Digest)
	}
	if other, _ := resolve("plain", spec.Opaque{"description": "e"}); other.Digest == first.Digest {
		t.Errorf("two bodies share the digest %q", first.Digest)
	}
	setup, err := plugin.Resolve(t.Context(), request("kind:local_setup", `{"description":"d","port":9007199254740993}`, ""))
	if err != nil || !strings.Contains(string(setup.GetResolve()), `"port":9007199254740993}`) {
		t.Errorf("a word of two parts, and a whole number no float holds: %s, %v", setup.GetResolve(), err)
	}
	for name, call := range map[string]struct {
		kind string
		body spec.Opaque
	}{
		"another kind's body": {"plain", spec.Opaque{"description": "d", "port": 1}},
		"an incomplete body":  {"plain", spec.Opaque{}},
		"another kind":        {"pod", spec.Opaque{"description": "d"}},
	} {
		if seen, failed := resolve(call.kind, call.body); !strings.HasPrefix(failed, "n: invalid: ") {
			t.Errorf("%s: answered %+v, error %q; want an invalid that names the node", name, seen, failed)
		}
	}

	raw := func(key, field string) error {
		_, err := plugin.Resolve(t.Context(), request(key, `{"description":"d"}`, field))
		return err
	}
	if err := raw("kind:plain", ""); err != nil {
		t.Errorf("a request without the optional grace: %v", err)
	}
	if err := raw("kind:plain", `,"later":1`); err == nil || !strings.Contains(err.Error(), "#NodeInput: later") {
		t.Errorf("a request with a field its definition does not have: %v", err)
	}
	longer := request("kind:plain", `{"description":"d"}`, "")
	longer.HeaderJson = bytes.Replace(longer.HeaderJson, []byte("{"), []byte(`{"later":1,`), 1)
	if _, err := plugin.Resolve(t.Context(), longer); err == nil || !strings.Contains(err.Error(), "#CallHeader: later") {
		t.Errorf("a header with a field its definition does not have: %v", err)
	}
	if seen, failed := plugintest.Resolve(t.Context(), t, plugin, "plain", spec.NodeInput{Identity: "no name", Body: spec.Opaque{"description": "d"}}); !strings.Contains(failed, "invalid: #NodeInput: identity") {
		t.Errorf("a node without a proper name: answered %+v, error %q", seen, failed)
	}
	if err := raw("verb:plain", ""); err == nil {
		t.Error("a key of another role was served")
	}

	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if err := raw("kind:plain", ""); err != nil {
				t.Errorf("one of several calls at once: %v", err)
			}
		})
	}
	group.Wait()
}

func TestAKindReportsEachBrokenRule(t *testing.T) {
	plugin := plugintest.Start(t, "./testdata/kind", nil)
	validate := func(description string) ([]spec.Diagnostic, string) {
		return plugintest.Validate(t.Context(), t, plugin, "local_setup", spec.ValidateInput{Identity: "ns.n", Body: spec.Opaque{"description": description}})
	}
	if seen, failed := validate("good"); failed != "" || seen == nil || len(seen) != 0 {
		t.Errorf("a good node: %+v, error %q, want an empty list", seen, failed)
	}
	seen, failed := validate("a bad or worse text")
	want := []spec.Diagnostic{{Severity: spec.SeverityError, Path: "ns.n", Message: "bad"}, {Severity: spec.SeverityError, Path: "ns.n", Message: "worse"}}
	if failed != "" || len(seen) != 2 || seen[0] != want[0] || seen[1] != want[1] {
		t.Errorf("two broken rules: %+v, error %q, want %+v", seen, failed, want)
	}
	if seen, failed := validate("unreadable"); failed != "ns.n: not_found: there is no file" {
		t.Errorf("a node that cannot be judged: %+v, error %q", seen, failed)
	}
}

// TestADeploymentKindTakesTheBodyCoreDerives (D-SCH-10): its module has the row alone, so the body core has held to
// the document schema is taken as it is, and the kind's rules still judge it.
func TestADeploymentKindTakesTheBodyCoreDerives(t *testing.T) {
	plugin := plugintest.Start(t, "./testdata/kind", nil)
	body := spec.Opaque{"description": "a bad text", "disposable": true, "port": 1}
	out, failed := plugintest.Resolve(t.Context(), t, plugin, "far_host", spec.NodeInput{Identity: "n", Body: body})
	if failed != "" || out.Value["disposable"] != true || out.Value["description"] != "a bad text" {
		t.Errorf("resolve answered %+v, error %q", out, failed)
	}
	seen, failed := plugintest.Validate(t.Context(), t, plugin, "far_host", spec.ValidateInput{Identity: "n", Body: body})
	if failed != "" || len(seen) != 1 || seen[0].Message != "bad" {
		t.Errorf("validate answered %+v, error %q", seen, failed)
	}
}

// request is a call as core writes it: the body as text, and a field after those of the contract.
func request(key, body, field string) *pb.ResolveInput {
	return &pb.ResolveInput{
		Resolve:    fmt.Appendf(nil, `{"identity":"n","body":%s,"reference":{}%s}`, body, field),
		HeaderJson: fmt.Appendf(nil, `{"call_id":"%032d","key":%q,"project":"sha256:%064d","deadline":"60s"}`, 0, key, 0),
	}
}
