package packagekit

import (
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
)

func testPackaging() *spec.Packaging {
	return &spec.Packaging{
		Name:       "charly",
		Maintainer: "Test Maintainer <test@example.com>",
		Variant: map[string]*spec.PackagingVariant{
			"charly":  {Plugin: []string{"plugin-doctor", "plugin-clean"}},
			"minimal": {Plugin: []string{"plugin-doctor"}},
			"full":    {Plugin: []string{"plugin-doctor", "plugin-clean", "plugin-secrets"}},
			"broken":  {Plugin: []string{"plugin-nope"}},
		},
		Formats: map[string]*spec.PackagingFormat{
			"deb":       {},
			"archlinux": {OptDepends: map[string]string{"qemu-full": "full-system VM support"}},
			"rpm":       {},
			"apk":       {},
			"ipk":       {},
			"msix":      {Publisher: "CN=OpenCharly"},
		},
	}
}

func TestResolveVariant(t *testing.T) {
	pkg := testPackaging()
	cases := []struct {
		format, variant, wantName string
		wantPlugins               []string
	}{
		{"deb", "", "charly", []string{"plugin-doctor", "plugin-clean"}},       // "" → the variant keyed by the name
		{"deb", "minimal", "charly-minimal", []string{"plugin-doctor"}},        // any other variant → charly-<variant>
		{"archlinux", "", "charly", []string{"plugin-doctor", "plugin-clean"}}, // the family is the same in every format
		{"archlinux", "full", "charly-full", []string{"plugin-doctor", "plugin-clean", "plugin-secrets"}},
		{"rpm", "charly", "charly", []string{"plugin-doctor", "plugin-clean"}}, // naming the name-keyed variant is the plain package
	}
	for _, c := range cases {
		name, v, err := ResolveVariant(pkg, c.format, c.variant)
		if err != nil {
			t.Errorf("ResolveVariant(%q, %q): %v", c.format, c.variant, err)
			continue
		}
		if name != c.wantName {
			t.Errorf("ResolveVariant(%q, %q) name = %q, want %q", c.format, c.variant, name, c.wantName)
		}
		if !reflect.DeepEqual(v.Plugin, c.wantPlugins) {
			t.Errorf("ResolveVariant(%q, %q) plugins = %v, want %v", c.format, c.variant, v.Plugin, c.wantPlugins)
		}
	}
}

func TestResolveVariantUnknown(t *testing.T) {
	pkg := testPackaging()
	if _, _, err := ResolveVariant(pkg, "deb", "nope"); err == nil {
		t.Fatal("expected error for unknown variant")
	}
	if _, _, err := ResolveVariant(pkg, "nope", ""); err == nil {
		t.Fatal("expected error for unknown format")
	}
}

func TestVariantNames(t *testing.T) {
	pkg := testPackaging()
	got := VariantNames(pkg)
	want := []string{"charly", "broken", "full", "minimal"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("VariantNames = %v, want %v", got, want)
	}
}

func TestFamilyNames(t *testing.T) {
	pkg := testPackaging()
	// The variant keyed by the name is plain `charly`; every other variant is `charly-<v>`.
	got := FamilyNames(pkg)
	want := []string{"charly", "charly-broken", "charly-full", "charly-minimal"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FamilyNames = %v, want %v", got, want)
	}
}
