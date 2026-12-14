package loaderkit

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// docFrom parses a YAML document string into its root node.
func docFrom(t *testing.T, s string) *yaml.Node {
	t.Helper()
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(s), &n); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	return &n
}

// podThreaded recognizes `pod` as a kind that nests members and `http` as a sugar verb whose
// scalar-shorthand primary is `http` — enough to exercise classify + desugar + member nesting.
var podThreaded = spec.Threaded{
	Kinds:            map[string]bool{"pod": true},
	DeploySubstrates: map[string]bool{},
	StructuralKinds:  map[string]bool{"pod": true},
}

func TestParseDoc_Entity(t *testing.T) {
	dirs, pp, err := ParseDoc(docFrom(t, `
web:
  pod:
    from: img
`), podThreaded)
	if err != nil {
		t.Fatalf("ParseDoc: %v", err)
	}
	if len(dirs) != 0 {
		t.Errorf("directives = %v, want none", dirs)
	}
	if len(pp.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(pp.Nodes))
	}
	n := pp.Nodes[0]
	if n.Name != "web" || n.Disc != "pod" {
		t.Errorf("node = %q/%q, want web/pod", n.Name, n.Disc)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(n.Body), &body); err != nil {
		t.Fatalf("body json: %v", err)
	}
	if body["from"] != "img" {
		t.Errorf("body.from = %v, want img", body["from"])
	}
}

func TestParseDoc_DirectivesSkipped(t *testing.T) {
	dirs, pp, err := ParseDoc(docFrom(t, `
repo: github.com/opencharly/charly
web:
  pod:
    from: img
`), podThreaded)
	if err != nil {
		t.Fatalf("ParseDoc: %v", err)
	}
	// repo is a doc directive — skipped from the entity nodes.
	if len(pp.Nodes) != 1 || pp.Nodes[0].Name != "web" {
		t.Fatalf("nodes = %+v, want just web", pp.Nodes)
	}
	if len(dirs) != 1 || dirs["repo"] == nil {
		t.Fatalf("directives = %v, want the repo directive collected", dirs)
	}
}

// A step is written one way (D-VERB-5): the parse hands it on as it is and records its verb.
func TestParseDoc_StepReachesTheBodyAsWritten(t *testing.T) {
	_, pp, err := ParseDoc(docFrom(t, `
web:
  pod:
    from: img
    step:
      - check: it serves
        http: {url: "http://localhost/"}
`), podThreaded)
	if err != nil {
		t.Fatalf("ParseDoc: %v", err)
	}
	body := string(pp.Nodes[0].Body)
	if !strings.Contains(body, `"http":{"url":"http://localhost/"}`) || strings.Contains(body, "plugin") {
		t.Fatalf("step was rewritten: %s", body)
	}
	if !slices.ContainsFunc(pp.Words, func(w spec.WordUse) bool { return w.Class == "verb" && w.Word == "http" }) {
		t.Fatalf("words = %+v, want the http verb", pp.Words)
	}
}

func TestParseDoc_MemberChild(t *testing.T) {
	_, pp, err := ParseDoc(docFrom(t, `
web:
  pod:
    from: img
  db:
    pod:
      from: dbimg
`), podThreaded)
	if err != nil {
		t.Fatalf("ParseDoc: %v", err)
	}
	if len(pp.Nodes) != 1 {
		t.Fatalf("top nodes = %d, want 1", len(pp.Nodes))
	}
	if len(pp.Nodes[0].Children) != 1 || pp.Nodes[0].Children[0].Name != "db" {
		t.Fatalf("children = %+v, want one 'db'", pp.Nodes[0].Children)
	}
}

func TestParseDoc_NoDiscriminatorErrors(t *testing.T) {
	if _, _, err := ParseDoc(docFrom(t, `
web:
  from: img
`), podThreaded); err == nil {
		t.Fatal("want an error for a node with no kind discriminator")
	}
}

func TestParseDoc_DuplicateNameErrors(t *testing.T) {
	if _, _, err := ParseDoc(docFrom(t, `
web:
  pod:
    from: a
web:
  pod:
    from: b
`), podThreaded); err == nil {
		t.Fatal("want a duplicate-name error")
	}
}

// bodyMap decodes a node's kind-value body.
func bodyMap(t *testing.T, body json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	return m
}
