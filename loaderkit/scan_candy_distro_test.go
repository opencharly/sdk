package loaderkit

import (
	"reflect"
	"testing"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// TestScanInlineCandy_Distro pins that a candy's authored `os_override:` sections reach its view
// as sorted distro tags: a consumer compiling for a venue that names this candy as its image
// reads them instead of the operator host's distro (opencharly/plugin-build#106). The
// image-independent base section a manager package or package repository lands on is not a
// distro tag and stays out of the view.
func TestScanInlineCandy_Distro(t *testing.T) {
	for _, tc := range []struct {
		name     string
		doc      string
		want     []string
		wantBase bool
	}{
		{
			name: "two os_override sections",
			doc:  "name: probe-pkg\nos_override:\n  ubuntu:\n    package:\n      - cowsay\n  debian:\n    package:\n      - cowsay\n",
			want: []string{"debian", "ubuntu"},
		},
		{
			name:     "base package section excluded",
			doc:      "name: probe-pkg\npackage:\n  - pip:demo\nos_override:\n  ubuntu:\n    package:\n      - cowsay\n",
			want:     []string{"ubuntu"},
			wantBase: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ly := &spec.CandyYAML{}
			if err := yaml.Unmarshal([]byte(tc.doc), ly); err != nil {
				t.Fatalf("decode an authored candy: %v", err)
			}

			m, v, _, err := ScanInlineCandy("probe-pkg", t.TempDir(), ly)
			if err != nil {
				t.Fatal(err)
			}
			if _, hasBase := m.TagSections[deploykit.PackageBaseSection]; hasBase != tc.wantBase {
				t.Fatalf("fixture precondition: TagSections has base=%v, want %v", hasBase, tc.wantBase)
			}
			if !reflect.DeepEqual(v.Distro, tc.want) {
				t.Fatalf("CandyView.Distro = %v, want %v", v.Distro, tc.want)
			}
		})
	}
}
