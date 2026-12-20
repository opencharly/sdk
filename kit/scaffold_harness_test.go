package kit

// scaffold_harness_test.go — the harness section ScaffoldCandy writes shows nodes in DESIGN's shape:
// each commented `skill:`, `marketplace:` and `hook:` example decodes into spec's generated type for
// its kind with unknown fields refused, so a field the schema does not have fails here.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// harnessExamples returns the commented node examples after the scaffold's HARNESS SKILL marker,
// uncommented: one YAML document per `# ----` section, keyed by the section's heading.
func harnessExamples(t *testing.T, scaffolded string) map[string]string {
	t.Helper()
	i := strings.Index(scaffolded, "# ---- HARNESS SKILL")
	if i < 0 {
		t.Fatal("the scaffold has no HARNESS SKILL section")
	}
	out := map[string]string{}
	var heading string
	var doc []string
	flush := func() {
		if heading != "" && len(doc) > 0 {
			out[heading] = strings.Join(doc, "\n") + "\n"
		}
		doc = nil
	}
	for line := range strings.SplitSeq(scaffolded[i:], "\n") {
		switch {
		case strings.HasPrefix(line, "# ----"):
			flush()
			heading = strings.TrimSpace(strings.Trim(line, "#- "))
		case strings.HasPrefix(line, "#   "):
			doc = append(doc, strings.TrimPrefix(line, "#   "))
		}
	}
	flush()
	return out
}

// decodeStrict decodes the one node of a scaffolded example: `<name>: {<kind>: <body>}`, its body
// into T with every field known to T.
func decodeStrict[T any](t *testing.T, section, kind, doc string) {
	t.Helper()
	var node map[string]map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(doc), &node); err != nil {
		t.Fatalf("%s: the example is not YAML: %v\n%s", section, err, doc)
	}
	if len(node) != 1 {
		t.Fatalf("%s: want one node, got %d:\n%s", section, len(node), doc)
	}
	for name, kinds := range node {
		body, ok := kinds[kind]
		if !ok || len(kinds) != 1 {
			t.Fatalf("%s: node %q carries %v, want exactly the %s kind", section, name, kinds, kind)
		}
		raw, err := yaml.Marshal(&body)
		if err != nil {
			t.Fatal(err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		var v T
		if err := dec.Decode(&v); err != nil {
			t.Errorf("%s: node %q is not a %s in spec's shape: %v\n%s", section, name, kind, err, raw)
		}
	}
}

// TestScaffoldCandy_HarnessExamplesAreInSpecsShape — the scaffold's skill, marketplace and hook
// examples carry only fields of #Skill, #Marketplace (and #MarketplaceFamily) and #Hook.
func TestScaffoldCandy_HarnessExamplesAreInSpecsShape(t *testing.T) {
	dir := t.TempDir()
	if err := ScaffoldCandy(dir, "demo"); err != nil {
		t.Fatalf("ScaffoldCandy: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, DefaultCandyDir, "demo", spec.UnifiedFileName))
	if err != nil {
		t.Fatal(err)
	}
	ex := harnessExamples(t, string(raw))
	for section, check := range map[string]func(string){
		"HARNESS SKILL (optional)":    func(d string) { decodeStrict[spec.Skill](t, "HARNESS SKILL", "skill", d) },
		"MARKETPLACE (once per repo)": func(d string) { decodeStrict[spec.Marketplace](t, "MARKETPLACE", "marketplace", d) },
		"HARNESS HOOK (optional)":     func(d string) { decodeStrict[spec.Hook](t, "HARNESS HOOK", "hook", d) },
	} {
		doc, ok := ex[section]
		if !ok {
			t.Errorf("the scaffold has no %q example", section)
			continue
		}
		check(doc)
	}
}

// TestScaffoldCandy_TheSkillExampleNamesItsLocation — the skill example names its file by its
// `location`, never inlines its prose.
func TestScaffoldCandy_TheSkillExampleNamesItsLocation(t *testing.T) {
	dir := t.TempDir()
	if err := ScaffoldCandy(dir, "demo"); err != nil {
		t.Fatalf("ScaffoldCandy: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, DefaultCandyDir, "demo", spec.UnifiedFileName))
	if err != nil {
		t.Fatal(err)
	}
	skill := harnessExamples(t, string(raw))["HARNESS SKILL (optional)"]
	if !strings.Contains(skill, "location: .agents/skills/demo/SKILL.md") {
		t.Errorf("the skill example names no location for the candy's skill:\n%s", skill)
	}
	if strings.Contains(skill, "content:") {
		t.Errorf("the skill example inlines its prose:\n%s", skill)
	}
}
