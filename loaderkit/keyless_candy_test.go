package loaderkit

import (
	"testing"

	"go.yaml.in/yaml/v4"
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
