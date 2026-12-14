// node_childform_test.go — check-coverage for the COMPACT node-form grammar over the PARSED node
// (parser consolidation F2.1/five-bridge-test-files: MOVED from charly's node_childform_test.go,
// rewritten against spec.ParsedNode produced by loaderkit.ParseDoc — the genericNode bridge the
// original drove is deleted): an entity is `<name>: {<kind>: <FULL BODY>, <member-name>:
// <entity>…}` — collections and the ordered `plan:` step list live INLINE in the kind value,
// member children stay named children under a deployable kind, and every residual old-shape
// data/step child is a hard load error pointing at `charly migrate`. These tests PIN the NEW
// grammar's accept/reject behavior at the parse mechanism itself.
package loaderkit

import (
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// parseDocNodes parses a node-form YAML doc to its parsed nodes via the production parse.
func parseDocNodes(t *testing.T, nodeform string) []spec.ParsedNode {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(nodeform), &doc); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	_, pp, err := ParseDoc(&doc, candyThreaded)
	if err != nil {
		t.Fatalf("ParseDoc: %v", err)
	}
	return pp.Nodes
}

// parseDocNodesErr is the error-expecting twin of parseDocNodes.
func parseDocNodesErr(t *testing.T, nodeform string) error {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(nodeform), &doc); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	_, _, err := ParseDoc(&doc, candyThreaded)
	return err
}

// TestChildForm_ParseAssemble: a compact-form candy with scalars + composition +
// collections + an inline plan parses as ONE node and BuildCandy folds the
// COMPLETE Candy. The plan step's `file:` sugar key is desugared at parse time
// into the internal plugin/plugin_input envelope.
func TestChildForm_ParseAssemble(t *testing.T) {
	nodeform := "redis:\n" +
		"  candy:\n" +
		"    status: working\n" +
		"    candy: [supervisord]\n" +
		"    package: [redis, redis-cli]\n" +
		"    env: {REDIS_PORT: \"6379\"}\n" +
		"    plan:\n" +
		"      - check: binary exists\n" +
		"        file: /usr/bin/redis-server\n"
	nodes := parseDocNodes(t, nodeform)
	if len(nodes) != 1 || nodes[0].Disc != "candy" {
		t.Fatalf("want one candy node, got %d (disc %q)", len(nodes), nodes[0].Disc)
	}
	if len(nodes[0].Children) != 0 {
		t.Fatalf("a compact candy node has no member children, got %d", len(nodes[0].Children))
	}
	_, ic, err := BuildCandy(nodes[0])
	if err != nil {
		t.Fatalf("BuildCandy: %v", err)
	}
	c := ic.CandyYAML
	if c.Status != "working" {
		t.Errorf("scalar lost: status=%q", c.Status)
	}
	if len(c.Package) != 2 {
		t.Errorf("inline package collection not folded: %v", c.Package)
	}
	if len(c.Candy) != 1 {
		t.Errorf("inline composition not folded: %v", c.Candy)
	}
	if c.Env["REDIS_PORT"] != "6379" {
		t.Errorf("inline env map not folded: %v", c.Env)
	}
	if len(c.Plan) != 1 {
		t.Fatalf("inline plan step not folded: %d", len(c.Plan))
	}
	// The parse-time desugar rewrote the `file:` sugar into the internal envelope.
	op := c.Plan[0].Op
	if op.Plugin != "file" {
		t.Errorf("step sugar not desugared: plugin=%q, want file", op.Plugin)
	}
	if op.PluginInput["file"] != "/usr/bin/redis-server" {
		t.Errorf("scalar shorthand not folded onto the primary: %v", op.PluginInput)
	}
}

// TestChildForm_OldShapeDataChildRejected: a residual old-shape DATA child
// (`redis-package: {package: […]}`) under a non-deployable kind is a hard error
// pointing at `charly migrate` — collections live INLINE now.
func TestChildForm_OldShapeDataChildRejected(t *testing.T) {
	err := parseDocNodesErr(t, "redis:\n"+
		"  candy: {}\n"+
		"  redis-package:\n"+
		"    package: [redis]\n")
	if err == nil || !strings.Contains(err.Error(), "is not allowed") {
		t.Fatalf("expected old-shape data-child rejection, got %v", err)
	}
	if !strings.Contains(err.Error(), "charly migrate") {
		t.Errorf("rejection must hint at `charly migrate`, got %v", err)
	}
}

// TestChildForm_OldShapeStepChildRejected: a residual old-shape STEP child
// (`shop-step-0: {check: …}`) under a DEPLOYABLE kind parses as a member child,
// but the step mapping carries no kind discriminator — rejected with the
// migrate hint (steps live in the inline `plan:` list now).
func TestChildForm_OldShapeStepChildRejected(t *testing.T) {
	err := parseDocNodesErr(t, "shop:\n"+
		"  pod: {image: coder}\n"+
		"  shop-step-0:\n"+
		"    check: reaches the cache\n"+
		"    command: redis-cli ping\n")
	if err == nil || !strings.Contains(err.Error(), "no kind discriminator") {
		t.Fatalf("expected old-shape step-child rejection, got %v", err)
	}
	if !strings.Contains(err.Error(), "charly migrate") {
		t.Errorf("rejection must hint at `charly migrate`, got %v", err)
	}
}

// TestChildForm_TwoKindKeysRejected: an entity carries exactly ONE kind
// discriminator — a second kind key (equally: a member child NAMED like a kind
// word) is a hard parse error.
func TestChildForm_TwoKindKeysRejected(t *testing.T) {
	err := parseDocNodesErr(t, "weird:\n"+
		"  candy: {}\n"+
		"  pod: {image: coder}\n")
	if err == nil || !strings.Contains(err.Error(), "two kind discriminators") {
		t.Fatalf("expected two-kind-discriminators rejection, got %v", err)
	}
}

// TestChildForm_WrongKindChild: a non-deployable kind (candy) may NOT nest a
// sub-entity member (a pod) — only deployable kinds (#ResourceKind) or an
// external structural plugin kind do (here: the Threaded.StructuralKinds data).
func TestChildForm_WrongKindChild(t *testing.T) {
	err := parseDocNodesErr(t, "redis:\n  candy: {}\n  inner:\n    pod: {image: x}\n")
	if err == nil || !strings.Contains(err.Error(), "is not allowed") {
		t.Fatalf("expected wrong-kind-child rejection, got %v", err)
	}
	if !strings.Contains(err.Error(), "charly migrate") {
		t.Errorf("rejection must hint at `charly migrate`, got %v", err)
	}
}

// TestChildForm_NoKindNamesTheOffendingKeys pins the DIAGNOSTIC contract of the no-kind rejection:
// it must name the keys it could not classify, and it must state BOTH documented causes rather
// than asserting one. An entity keyed on an out-of-process plugin kind whose provider is not
// registered is NOT the same defect as a leftover named child, and the parse cannot tell them
// apart — reporting the second for the first sends the reader to a command that cannot help
// (opencharly/opencharly#437). This case is the real one, reduced: `examplestructkind` is an
// out-of-process plugin kind, absent from candyThreaded's threaded kind set.
func TestChildForm_NoKindNamesTheOffendingKeys(t *testing.T) {
	err := parseDocNodesErr(t, "check-structkind:\n"+
		"  examplestructkind:\n"+
		"    disposable: true\n")
	if err == nil {
		t.Fatal("expected a no-kind-discriminator rejection")
	}
	msg := err.Error()
	if !strings.Contains(msg, "no kind discriminator") {
		t.Errorf("must keep the phrase the sibling tests assert, got %v", msg)
	}
	if !strings.Contains(msg, `"examplestructkind"`) {
		t.Errorf("must NAME the key it could not classify, got %v", msg)
	}
	if !strings.Contains(msg, "OUT-OF-PROCESS plugin kind") {
		t.Errorf("must name the plugin-kind cause, got %v", msg)
	}
	if !strings.Contains(msg, "charly migrate") {
		t.Errorf("must keep the migration remedy for the other cause, got %v", msg)
	}
}

// TestChildForm_NoKindEmptyNode: a node with NO keys has no kind either — the message must still
// read as a sentence rather than printing an empty key list.
func TestChildForm_NoKindEmptyNode(t *testing.T) {
	err := parseDocNodesErr(t, "empty-node: {}\n")
	if err == nil {
		t.Fatal("expected a no-kind-discriminator rejection for an empty node")
	}
	if !strings.Contains(err.Error(), "the node is empty") {
		t.Errorf("empty node must be named as such, got %v", err)
	}
}
