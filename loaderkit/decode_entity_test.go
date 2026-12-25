package loaderkit

// decode_entity_test.go — relocated from charly/listen_opaque_gate_test.go +
// charly/localpkg_test.go's TestLocalPkgMapRejectsScalar (K1 unit 1): both tests exercise the
// per-entity CUE decode mechanism directly (decode_entity.go), with zero charly-core dependency.
// Package loaderkit (white-box) — TestLibvirtListeners_OpaqueNotExpander asserts against the
// unexported cueShorthandExpanders map + implementsJSONUnmarshaler.

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// TestLibvirtListeners_OpaqueNotExpander locks the P1.4 fix: LibvirtGraphicsListeners
// is a json.Unmarshaler (so the CUE normalizer short-circuits it and cue.Value.Decode
// runs its tri-shape UnmarshalJSON on BOTH the YAML and the opaque substrate-decode
// path), and it is therefore NOT registered in cueShorthandExpanders — a re-added
// expander entry (or a lost UnmarshalJSON) would reintroduce the check-cross-vm-http
// regression.
func TestLibvirtListeners_OpaqueNotExpander(t *testing.T) {
	if !implementsJSONUnmarshaler(reflect.TypeOf(spec.LibvirtGraphicsListeners{})) {
		t.Fatal("LibvirtGraphicsListeners must implement json.Unmarshaler (the opaque-decode path)")
	}
	if _, ok := cueShorthandExpanders[reflect.TypeOf(spec.LibvirtGraphicsListeners{})]; ok {
		t.Fatal("LibvirtGraphicsListeners must NOT be in cueShorthandExpanders — its UnmarshalJSON serves both read paths")
	}
	// The scalar shorthand the vm web-vm bed uses decodes on the JSON (opaque) path.
	var ll spec.LibvirtGraphicsListeners
	if err := json.Unmarshal([]byte(`"127.0.0.1"`), &ll); err != nil {
		t.Fatalf("scalar listen shorthand must decode on the opaque path: %v", err)
	}
	if len(ll) != 1 || ll[0].Type != "address" || ll[0].Address != "127.0.0.1" {
		t.Fatalf("unexpected decode: %+v", ll)
	}
}

// TestPackagingRejectsScalar: the `packaging:` of a candy is #Packaging of spec, so a scalar is refused
// and a map decodes into CandyYAML.Packaging.
func TestPackagingRejectsScalar(t *testing.T) {
	decode := func(body string) (spec.CandyYAML, error) {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatalf("parse: %v", err)
		}
		root := spec.MappingRoot(&doc)
		if root == nil {
			t.Fatalf("test candy body is not a mapping")
		}
		var ly spec.CandyYAML
		err := DecodeEntityViaCUE(root, reflect.TypeOf(spec.CandyYAML{}), &ly, "test-candy")
		return ly, err
	}

	if _, err := decode("name: t\npackaging: charly\n"); err == nil {
		t.Error("scalar packaging: should be rejected by CUE (#Packaging struct shape), got nil error")
	}

	ly, err := decode(`name: t
packaging:
  name: charly
  depend:
    deb: [curl]
  variant:
    minimal:
      plugin: [box]
`)
	if err != nil {
		t.Fatalf("map form should decode, got %v", err)
	}
	if ly.Packaging == nil {
		t.Fatal("decoded packaging = nil")
	}
	if ly.Packaging.Name != "charly" {
		t.Errorf("decoded packaging = %+v, want name=charly", ly.Packaging)
	}
	if ly.Packaging.Variant["minimal"] == nil || len(ly.Packaging.Variant["minimal"].Plugin) != 1 {
		t.Errorf("decoded variant = %+v, want minimal with one plugin", ly.Packaging.Variant)
	}
	if len(ly.Packaging.Depend["deb"]) != 1 {
		t.Errorf("decoded depend = %+v, want deb with one package", ly.Packaging.Depend)
	}
}
