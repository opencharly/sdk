package plugintest_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/sdk/plugintest"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func pairing(word, name string, config spec.Opaque) spec.BindInput {
	return spec.BindInput{Need: spec.BindNeed{Type: spec.Word(word), Name: spec.Text(name), Config: config}, Provide: &spec.BindProvide{Node: "house", Config: spec.Opaque{}}, Deployment: "ns.guest"}
}

func TestATypeBindsWhatItCarriesUnderItsName(t *testing.T) {
	door := plugintest.Start(t, "./testdata/type", nil)
	got, failed := plugintest.Bind(t.Context(), t, door, pairing("door", "front", spec.Opaque{"color": "red"}))
	want := spec.Binding{"door": map[string]any{"color": "red", "by": "house"}, "name": "front"}
	if failed != "" || !reflect.DeepEqual(got, want) {
		t.Errorf("bound %v, error %q, want %v", got, failed, want)
	}
	if got, failed := plugintest.Bind(t.Context(), t, door, pairing("door", "closed", nil)); failed != "ns.guest: not_found: there is no such door" {
		t.Errorf("a pairing the type refuses: %v, error %q", got, failed)
	}
	if got, failed := plugintest.Bind(t.Context(), t, door, pairing("window", "front", nil)); !strings.HasPrefix(failed, "ns.guest: invalid: ") {
		t.Errorf("another type: %v, error %q", got, failed)
	}
}

func TestATypeWithBindNameBindsItsName(t *testing.T) {
	badge := plugintest.Start(t, "./testdata/plaintype", nil)
	got, failed := plugintest.Bind(t.Context(), t, badge, pairing("badge", "staff", nil))
	if want := (spec.Binding{"badge": map[string]any{}, "name": "staff"}); failed != "" || !reflect.DeepEqual(got, want) {
		t.Errorf("bound %v, error %q, want %v", got, failed, want)
	}
	raw := func(key, field string) error {
		_, err := badge.Bind(t.Context(), &pb.BindInput{
			Bind:       fmt.Appendf(nil, `{"need":{"type":"badge","name":"staff","config":{}},"deployment":"guest"%s}`, field),
			HeaderJson: fmt.Appendf(nil, `{"call_id":"%032d","key":%q,"project":"sha256:%064d","deadline":"60s"}`, 0, key, 0),
		})
		return err
	}
	if err := raw("type:badge", ""); err != nil {
		t.Errorf("a request as core writes it: %v", err)
	}
	if err := raw("kind:badge", ""); err == nil {
		t.Error("a key of another role was served")
	}
	if err := raw("type:badge", `,"later":1`); err == nil || !strings.Contains(err.Error(), "#BindInput: later") {
		t.Errorf("a request with a field its definition does not have: %v", err)
	}
}

func TestATypeOffersBindOnlyWhenItHasOne(t *testing.T) {
	for _, c := range []struct{ pkg, method string }{
		{"./testdata/type", `{"door":["bind"]}`},
		{"./testdata/plaintype", `{"badge":["bind"]}`},
		{"./testdata/grantedtype", `{"lamp":[]}`},
	} {
		out, err := plugintest.Start(t, c.pkg, nil).Describe(t.Context(), &pb.Empty{})
		if err != nil || !strings.Contains(string(out.GetDescribe()), `"type":`+c.method) {
			t.Errorf("%s: describe %s, error %v, want the methods %s", c.pkg, out.GetDescribe(), err, c.method)
		}
	}
	lamp := plugintest.Start(t, "./testdata/grantedtype", nil)
	if _, err := lamp.Bind(t.Context(), &pb.BindInput{}); status.Code(err) != codes.Unimplemented {
		t.Errorf("a type that offers no bind answered one: %v", err)
	}
}
