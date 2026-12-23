package plugintest_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/sdk/plugintest"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

func pairing(word, name string, config spec.Opaque) spec.BindInput {
	return spec.BindInput{Need: spec.BindNeed{Type: spec.Word(word), Name: spec.Text(name), Config: config}, Provided_by: "house", Deployment: "ns.guest"}
}

func TestATypeBindsWhatItCarriesUnderItsName(t *testing.T) {
	door := plugintest.Start(t, "./testdata/type", nil)
	got, failed := plugintest.Bind(t.Context(), t, door, pairing("door", "front", spec.Opaque{"color": "red"}))
	want := spec.Opaque{"door": map[string]any{"color": "red", "by": "house"}, "name": "front"}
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

func TestATypeWithoutCodeBindsItsName(t *testing.T) {
	badge := plugintest.Start(t, "./testdata/plaintype", nil)
	got, failed := plugintest.Bind(t.Context(), t, badge, pairing("badge", "staff", nil))
	if want := (spec.Opaque{"badge": map[string]any{}, "name": "staff"}); failed != "" || !reflect.DeepEqual(got, want) {
		t.Errorf("bound %v, error %q, want %v", got, failed, want)
	}
	raw := func(key, field string) error {
		_, err := badge.Bind(t.Context(), &pb.BindInput{
			Bind:       fmt.Appendf(nil, `{"need":{"type":"badge","name":"staff","config":{}},"provided_by":"house","deployment":"guest"%s}`, field),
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
	if err := raw("type:badge", `,"later":1`); err == nil || !strings.Contains(err.Error(), "#BindInput.later") {
		t.Errorf("a request with a field its definition does not have: %v", err)
	}
}
