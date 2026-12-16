package loaderkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/spec"
)

// TestKeylessCandyIsTheDefaultNode pins DESIGN's default-node rule (D-PAT-3): a node with no kind
// key and a `description:` is a candy, while a node with neither keeps the unclassified-node
// diagnostic that names its keys.
func TestKeylessCandyIsTheDefaultNode(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("web:\n  description: a web server\n  package: [nginx]\n"), &doc); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	_, pp, err := ParseDoc(&doc, candyThreaded)
	if err != nil {
		t.Fatalf("a keyless candy was refused: %v", err)
	}
	if len(pp.Nodes) != 1 || pp.Nodes[0].Disc != "candy" {
		t.Fatalf("nodes = %+v, want one node of kind candy", pp.Nodes)
	}
	if err := parseDocNodesErr(t, "stray:\n  command: true\n"); err == nil {
		t.Fatal("a node with no kind key and no description was accepted")
	}
}

// TestKeylessBodyTakesTheFieldGate pins D-CANDY-1 on the keyless route: a node-form candy body
// carrying a retired field is refused with the same diagnosis the legacy route gives.
func TestKeylessBodyTakesTheFieldGate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charly.yml")
	if err := os.WriteFile(path, []byte("web:\n    description: a web server\n    version: 2026.1.0000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := ParseCandyManifest(path, candyThreaded, spec.CandyVocab{})
	if err == nil || !strings.Contains(err.Error(), "removed `version:` field") {
		t.Fatalf("a keyless body with version: was not refused by the field gate: %v", err)
	}
}

// TestNodeFormBoxRetainsFrom pins §14.1 on the route that carries it: the load path keeps the
// released selector in the node's body, where the box contract reads it.
func TestNodeFormBoxRetainsFrom(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("web-image:\n    description: a built image\n    from: builder:fixture\n"), &doc); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	_, pp, err := ParseDoc(&doc, candyThreaded)
	if err != nil {
		t.Fatalf("a keyless box was refused: %v", err)
	}
	if len(pp.Nodes) != 1 || pp.Nodes[0].Disc != "candy" {
		t.Fatalf("nodes = %+v, want one candy node", pp.Nodes)
	}
	if !strings.Contains(string(pp.Nodes[0].Body), `"from":"builder:fixture"`) {
		t.Fatalf("the node body dropped the box selector: %s", pp.Nodes[0].Body)
	}
}

// TestProjectFallbackTakesTheFieldGate pins the ParseDoc-failure route: a document with a retired
// top-level scalar still reaches the flat scan, and the scanned candy body is field-gated there too.
func TestProjectFallbackTakesTheFieldGate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charly.yml")
	body := "version: 2026.1.0000\nweb:\n    candy:\n        description: a web server\n        libvirt: '<domain/>'\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := ParseCandyManifest(path, candyThreaded, spec.CandyVocab{})
	if err == nil || !strings.Contains(err.Error(), "removed candy-level `libvirt:` field") {
		t.Fatalf("the fallback route admitted a retired candy field: %v", err)
	}
}

// TestFallbackRefusesFromNotDropsIt pins the fail-loud rule on the parse-failure route: the scan
// decodes a candy, which has no starting point, so a `from:` there is refused by name rather than
// accepted and thrown away.
func TestFallbackRefusesFromNotDropsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charly.yml")
	body := "version: 2026.1.0000\nweb-image:\n    candy:\n        description: a built image\n        from: builder:fixture\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := ParseCandyManifest(path, candyThreaded, spec.CandyVocab{})
	if err == nil || !strings.Contains(err.Error(), "carries no `from:`") {
		t.Fatalf("the fallback route did not refuse the selector by name: %v", err)
	}
}
