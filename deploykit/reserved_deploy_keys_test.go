package deploykit

import (
	"testing"

	"go.yaml.in/yaml/v4"
)

// The per-host writer's reserved keys are the contract's document directives (spec.DocDirectives),
// so the local document's `default:` and `section:` (DESIGN D-DEF-2, D-STORE-2) and the per-host
// `clean:` are never counted, or removed, as deploy entries. `defaults:` is no directive.
func TestReservedDeployKeysAreTheContractDirectives(t *testing.T) {
	for _, k := range []string{"default", "section", "clean", "ledger", "system", "provides", "sidecar", "version"} {
		if !reservedDeployKeys[k] {
			t.Errorf("%q must be reserved, not read as a deploy entry", k)
		}
	}
	if reservedDeployKeys["defaults"] {
		t.Error("`defaults` is no directive")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("default: {image_registry: ghcr.io/x}\nsection: {build: {concurrency: 2}}\nweb:\n  pod: {from: web-box}\n"), &doc); err != nil {
		t.Fatal(err)
	}
	if n := countDeployKeys(doc.Content[0]); n != 1 {
		t.Fatalf("countDeployKeys = %d, want 1 (only `web`)", n)
	}
}
