package loaderkit

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// keyless migrates a fixture written in the RETIRED authored form to the keyless node the parser
// takes: every `<name>: {candy: body}` becomes `<name>: body`, and a body without `description:`
// gains one. Tests keep authoring the old document — that is what a migration produces — while the
// parser accepts only the new form; TestAuthoredCandyWrapperIsRefused pins the refusal itself.
func keyless(t *testing.T, doc string) string {
	t.Helper()
	if strings.Contains(doc, "\n---") {
		parts := strings.Split(doc, "\n---")
		for i := range parts {
			parts[i] = keyless(t, parts[i])
		}
		return strings.Join(parts, "\n---")
	}
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(doc), &n); err != nil {
		return doc // not YAML in a shape this helper understands; leave it to the parser under test
	}
	if len(n.Content) != 1 || n.Content[0].Kind != yaml.MappingNode {
		return doc
	}
	root := n.Content[0]
	// A top-level `candy:` wrapper (the legacy repo-root manifest) becomes the node `fixture:`,
	// keeping any sibling entities (skill:, hook:, …) beside it.
	if v := findKey(root, "candy"); v != nil && v.Kind == yaml.MappingNode {
		if !hasKey(v, "description") {
			v.Content = append([]*yaml.Node{
				{Kind: yaml.ScalarNode, Value: "description"},
				{Kind: yaml.ScalarNode, Value: "fixture"},
			}, v.Content...)
		}
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == "candy" {
				root.Content[i].Value = "fixture"
				break
			}
		}
	}
	changed := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		val := root.Content[i+1]
		if val.Kind != yaml.MappingNode {
			continue
		}
		for k := 0; k+1 < len(val.Content); k += 2 {
			if val.Content[k].Value != "candy" || val.Content[k+1].Kind != yaml.MappingNode {
				continue
			}
			body := val.Content[k+1]
			if !hasKey(body, "description") {
				body.Content = append([]*yaml.Node{
					{Kind: yaml.ScalarNode, Value: "description"},
					{Kind: yaml.ScalarNode, Value: "fixture"},
				}, body.Content...)
			}
			root.Content[i+1] = body
			changed = true
			break
		}
	}
	if !changed {
		return doc
	}
	out, err := yaml.Marshal(root)
	if err != nil {
		return doc
	}
	return string(out)
}

func findKey(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func hasKey(m *yaml.Node, key string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return true
		}
	}
	return false
}
