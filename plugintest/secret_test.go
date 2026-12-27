package plugintest

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

func TestASecretDriverServesItsFourMethods(t *testing.T) {
	plugin := Start(t, "./testdata/secret", nil)
	out, err := plugin.Describe(t.Context(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	var d spec.DescribeOutput
	if err := json.Unmarshal(out.GetDescribe(), &d); err != nil {
		t.Fatal(err)
	}
	if got := d.Method.Driver["drawer"]; !slices.Equal(got, []spec.Word{"read", "write", "enumerate", "erase"}) {
		t.Errorf("describe names %v", got)
	}
	names := func(want ...spec.Name) {
		t.Helper()
		if got, failed := SecretNames(t.Context(), t, plugin, "drawer"); failed != "" || !slices.Equal(got, want) {
			t.Errorf("names %v, %q, want %v", got, failed, want)
		}
	}
	names()
	const none = `not_found: the drawer holds no secret "token"`
	if _, failed := ReadSecret(t.Context(), t, plugin, "drawer", "token"); failed != none {
		t.Errorf("a secret it does not hold: %q", failed)
	}
	for _, value := range [][]byte{[]byte("one\n"), {0, 0xff, '\n'}, {}} {
		if failed := WriteSecret(t.Context(), t, plugin, "drawer", "token", value); failed != "" {
			t.Fatalf("write %q: %s", value, failed)
		}
		if got, failed := ReadSecret(t.Context(), t, plugin, "drawer", "token"); failed != "" || !bytes.Equal(got, value) {
			t.Errorf("read %q, %q, want %q", got, failed, value)
		}
	}
	if failed := WriteSecret(t.Context(), t, plugin, "drawer", "other", nil); failed != "" {
		t.Fatal(failed)
	}
	names("other", "token")
	if failed := EraseSecret(t.Context(), t, plugin, "drawer", "token"); failed != "" {
		t.Fatal(failed)
	}
	names("other")
	if failed := EraseSecret(t.Context(), t, plugin, "drawer", "token"); failed != none {
		t.Errorf("a secret that is gone: %q", failed)
	}
	if _, failed := ReadSecret(t.Context(), t, plugin, "drawer", "stuck"); failed != "unavailable: the drawer is stuck" {
		t.Errorf("a store that does not answer: %q", failed)
	}
	if _, failed := ReadSecret(t.Context(), t, plugin, "shelf", "token"); !strings.HasPrefix(failed, "invalid: driver:drawer does not serve") {
		t.Errorf("another driver: %q", failed)
	}
}

// TestNoErrorQuotesASecret sends wrong messages with a value in them, and has the driver answer one (D-SEC-1).
func TestNoErrorQuotesASecret(t *testing.T) {
	plugin := Start(t, "./testdata/secret", nil)
	quiet := func(name string, err error, starts string) {
		t.Helper()
		raw, _ := json.Marshal(err)
		if err == nil || !strings.HasPrefix(err.Error(), starts) || strings.Contains(string(raw), "hunter2") {
			t.Errorf("%s: %v, %s, want %q and no value", name, err, raw, starts)
		}
	}
	for name, c := range map[string]struct{ in, starts string }{
		"a value that is no Base64": {`{"name":"token","value":"hunter2!"}`, "invalid: #SecretWrite: value: "},
		"a value that is no text":   {`{"name":"token","value":{"hunter2":1}}`, "invalid: #SecretWrite: value: "},
		"a wrong name":              {`{"name":"Token","value":"hunter2"}`, "invalid: #SecretWrite: name: "},
		"no JSON":                   {`{"name":"token","value":"hunter2`, "invalid: #SecretWrite: "},
	} {
		out, err := plugin.Write(t.Context(), &pb.WriteInput{Write: []byte(c.in), HeaderJson: header("driver:drawer")})
		quiet(name, callerror.Received(err, out.GetErrorJson()), c.starts)
	}
	out, err := plugin.Read(t.Context(), &pb.ReadInput{Read: []byte(`{"name":"spoiled"}`), HeaderJson: header("driver:drawer")})
	quiet("an answer that is no Base64", callerror.Received(err, out.GetErrorJson()), "internal: the answer of driver:drawer: #SecretValue: value: ")
}
