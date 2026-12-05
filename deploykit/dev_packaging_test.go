package deploykit

import (
	"slices"
	"testing"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// A check instance's scan is widened with the charly-packaging node of the running charly's
// release (D-CHK-4, D-CANDY-11); any other scan keeps its own refs.
func TestCheckInstanceRefsAddTheRunningReleasesPackagingNode(t *testing.T) {
	origExe, origVer := kit.CurrentCharlyExecutable, kit.CharlyVersionOf
	t.Cleanup(func() { kit.CurrentCharlyExecutable, kit.CharlyVersionOf = origExe, origVer })
	kit.CurrentCharlyExecutable = func() (string, error) { return "/refs-test/bin/charly", nil }
	kit.CharlyVersionOf = func(string) (string, error) { return "2026.338.1805", nil }

	own := []spec.ExtraCandyRef{{Ref: "@github.com/opencharly/layer-x:v1", Scope: spec.BoxScope("b")}}
	got, err := CheckInstanceRefs(own, true)
	if err != nil {
		t.Fatalf("CheckInstanceRefs: %v", err)
	}
	want := append(slices.Clone(own), spec.ExtraCandyRef{Ref: "@github.com/opencharly/charly/packaging:v2026.338.1805"})
	if !slices.Equal(got, want) {
		t.Errorf("check-instance refs = %v, want %v", got, want)
	}
	if !slices.Equal(own, []spec.ExtraCandyRef{{Ref: "@github.com/opencharly/layer-x:v1", Scope: spec.BoxScope("b")}}) {
		t.Errorf("CheckInstanceRefs mutated its input: %v", own)
	}
	if got, err := CheckInstanceRefs(own, false); err != nil || !slices.Equal(got, own) {
		t.Errorf("operator refs = %v (err %v), want the scan's own %v", got, err, own)
	}
}
