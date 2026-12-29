package kit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/opencharly/sdk/yamledit"
	"go.yaml.in/yaml/v4"
)

// yaml.go — helpers for authored YAML that every plugin and core share, without a word of any kind.

// SetByDotPath sets the field at dotpath (dot-separated keys) of the file at path to valueYAML,
// parsed as YAML so callers can pass scalars, lists, or maps. Only the lines of that field change
// (yamledit.Edit).
func SetByDotPath(path, dotpath, valueYAML string) error {
	parts := strings.Split(dotpath, ".")
	if parts[0] == "" {
		return fmt.Errorf("empty dotpath")
	}
	var value yaml.Node
	if err := yaml.Unmarshal([]byte(valueYAML), &value); err != nil {
		return fmt.Errorf("parsing value %q as YAML: %w", valueYAML, err)
	}
	leaf := &value
	if leaf.Kind == yaml.DocumentNode && len(leaf.Content) > 0 {
		leaf = leaf.Content[0]
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	out, err := yamledit.Edit(data, func(root *yaml.Node) error { return setNodeByPath(root, parts, leaf) })
	if err != nil {
		return fmt.Errorf("setting %s in %s: %w", dotpath, path, err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// setNodeByPath walks parts through a mapping tree, creating intermediate mapping nodes as needed, and
// replaces the leaf with newValue. Errors if any intermediate node is not a mapping.
func setNodeByPath(node *yaml.Node, parts []string, newValue *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("expected mapping at path segment %q, got kind %d", parts[0], node.Kind)
	}
	key := parts[0]
	rest := parts[1:]

	// Find existing child at key.
	childIdx := -1
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			childIdx = i + 1
			break
		}
	}

	if len(rest) == 0 {
		// Leaf assignment.
		if childIdx >= 0 {
			if newValue.LineComment == "" {
				newValue.LineComment = node.Content[childIdx].LineComment
			}
			node.Content[childIdx] = newValue
			return nil
		}
		node.Content = append(node.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
			newValue,
		)
		return nil
	}

	// Recurse into existing mapping or create one.
	if childIdx >= 0 {
		return setNodeByPath(node.Content[childIdx], rest, newValue)
	}
	newChild := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	node.Content = append(node.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		newChild,
	)
	return setNodeByPath(newChild, rest, newValue)
}

// SaveYAMLNodeFile marshals a node tree back to an arbitrary file path, preserving comments + key
// order (the yaml v4 Node round-trip). Shared by the scaffold/authoring engine (kit.AddBox) and
// charly core's box add-candy/rm-candy verbs — ONE marshal-to-file home (R3).
func SaveYAMLNodeFile(path string, root *yaml.Node) error {
	data, err := yaml.Marshal(root)
	if err != nil {
		return fmt.Errorf("marshalling %s: %w", filepath.Base(path), err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", filepath.Base(path), err)
	}
	return nil
}

// MappingChild looks up a key in a mapping node. Returns the value node or nil if missing.
func MappingChild(m *yaml.Node, key string) *yaml.Node {
	_, v := MappingEntry(m, key)
	return v
}

// MappingEntry is MappingChild with the key node as well, which carries the line the key is written
// on. yaml mapping nodes store [key, value, key, value, …].
func MappingEntry(m *yaml.Node, key string) (k, v *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}
