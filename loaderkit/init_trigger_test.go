package loaderkit

import (
	"testing"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// TestCandyTriggersInit_TagSectionServiceMatchesSharedPredicate proves the scan-time predicate
// still admits a service declared only under an `os_override:` tag section (graph admission), and
// that the shared service-trigger predicate the image-scoped reader uses answers true for that
// tag section and false for the empty base service map.
func TestCandyTriggersInit_TagSectionServiceMatchesSharedPredicate(t *testing.T) {
	var ly spec.CandyYAML
	if err := yaml.Unmarshal([]byte(`name: tag-svc-only
description: only a tagged service
os_override:
  arch:
    service:
      arch-svc:
        exec: /usr/bin/arch-svc
`), &ly); err != nil {
		t.Fatal(err)
	}
	m, v, _, err := ScanInlineCandy("tag-svc-only", t.TempDir(), &ly)
	if err != nil {
		t.Fatal(err)
	}
	sc := spec.ScannedCandy{Model: m, View: v}
	def := &spec.ResolvedInit{
		CandyFields:   []string{"service"},
		ServiceSchema: &spec.InitServiceSchema{ServiceTemplate: "[program:{{.Name}}]"},
	}

	if !candyTriggersInit(sc, def) {
		t.Fatal("candyTriggersInit = false, want true for an os_override tag-section service (graph admission)")
	}
	base := rawbody.DecodeMap[spec.Service](m.Service, "service")
	if deploykit.ServicesTriggerInit(base, def) {
		t.Errorf("ServicesTriggerInit(base) = true, want false for an empty base service map")
	}
	if !deploykit.ServicesTriggerInit(m.TagSections["arch"].Service, def) {
		t.Errorf("ServicesTriggerInit(tag arch) = false, want true for the arch tag-section service")
	}
}
