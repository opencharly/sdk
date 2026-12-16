package loaderkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/spec"
)

// TestAuthoredCandyWrapperIsRefused pins the one atomic rule of DESIGN §2: `kind:candy` is RESERVED
// for the node with no kind key, so a document that authors `candy:` is refused by both routes —
// the document parse (no kind discriminator: `candy` is never an authored discriminator) and the
// candy-manifest read (the wrapper is not a recognized shape).
func TestAuthoredCandyWrapperIsRefused(t *testing.T) {
	doc := "redis:\n    candy:\n        description: a cache\n"
	var ydoc yaml.Node
	if err := yaml.Unmarshal([]byte(doc), &ydoc); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParseDoc(&ydoc, candyThreaded); err == nil {
		t.Fatal("ParseDoc accepted an authored `candy:` discriminator")
	}
	path := filepath.Join(t.TempDir(), "charly.yml")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := ParseCandyManifest(path, candyThreaded, spec.CandyVocab{})
	if err == nil || !strings.Contains(err.Error(), "unrecognized candy manifest shape") {
		t.Fatalf("the manifest read accepted the wrapper: %v", err)
	}
}
