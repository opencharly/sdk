package yamledit

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Reshape is value, as JSON has it, in the form of a YAML tree that is made of the parts of old which say the same.
// Such a part has its comments, its quotes and the order of its keys still, wherever in value it stands now. A key whose
// value stands under another name now is that key with its new name. What no part of old says is written anew, its keys
// by name. The tree is for an edit of the document that old is a part of (Edit).
func Reshape(old *yaml.Node, value any) (*yaml.Node, error) {
	var plain any
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	numbers := json.NewDecoder(strings.NewReader(string(data)))
	numbers.UseNumber()
	if err := numbers.Decode(&plain); err != nil {
		return nil, err
	}
	r := reshaper{value: map[*yaml.Node]any{}, parts: map[string][]*yaml.Node{}, used: map[*yaml.Node]bool{}}
	if err := r.read(old); err != nil {
		return nil, err
	}
	return r.node(old, plain), nil
}

type reshaper struct {
	value map[*yaml.Node]any      // what each node of old says
	parts map[string][]*yaml.Node // the mappings and lists of old, by what they say
	used  map[*yaml.Node]bool     // the nodes of old that have a place in the new tree
}

// read finds what n and every node in it say.
func (r *reshaper) read(n *yaml.Node) error {
	value, err := valueOf(n)
	if err != nil {
		return err
	}
	r.value[n] = value
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		r.parts[text(value)] = append(r.parts[text(value)], n)
	}
	for _, child := range n.Content {
		if err := r.read(child); err != nil {
			return err
		}
	}
	return nil
}

// valueOf is what a node says, as JSON has it. A date is the text its author wrote.
func valueOf(n *yaml.Node) (any, error) {
	switch n.Kind {
	case yaml.AliasNode:
		return valueOf(n.Alias)
	case yaml.MappingNode:
		out := map[string]any{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			value, err := valueOf(n.Content[i+1])
			if err != nil {
				return nil, err
			}
			out[n.Content[i].Value] = value
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, element := range n.Content {
			var err error
			if out[i], err = valueOf(element); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	if n.ShortTag() == "!!timestamp" {
		return n.Value, nil
	}
	var value any
	err := n.Decode(&value)
	return value, err
}

// text is a value as JSON writes it, by which two are compared: 80 is 80 whatever read it.
func text(value any) string {
	data, _ := json.Marshal(value) // of nothing but what JSON has
	return string(data)
}

// take says that n has its place in the new tree, and all in it.
func (r *reshaper) take(n *yaml.Node) *yaml.Node {
	r.used[n] = true
	for _, child := range n.Content {
		r.take(child)
	}
	return n
}

// node is value as a tree. at is the part of old that stood in its place, or nil.
func (r *reshaper) node(at *yaml.Node, value any) *yaml.Node {
	says := text(value)
	if at != nil && text(r.value[at]) == says {
		return r.take(at)
	}
	if i := slices.IndexFunc(r.parts[says], func(n *yaml.Node) bool {
		return !r.used[n] && (at == nil || at.Kind != yaml.MappingNode || !slices.Contains(at.Content, n)) // see opened
	}); i >= 0 {
		return r.take(r.parts[says][i])
	}
	out := &yaml.Node{}
	switch value := value.(type) {
	case map[string]any:
		return r.mapping(at, value)
	case []any:
		return r.list(at, value)
	case json.Number:
		out.Kind, out.Tag, out.Value = yaml.ScalarNode, "!!int", value.String()
		if strings.ContainsAny(out.Value, ".eE") {
			out.Tag = "!!float"
		}
	default:
		_ = out.Encode(value) // a word, true, false or null, which all have a form in YAML
	}
	if at != nil {
		out.HeadComment, out.LineComment, out.FootComment = at.HeadComment, at.LineComment, at.FootComment
	}
	return out
}

func (r *reshaper) list(at *yaml.Node, value []any) *yaml.Node {
	out := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	var before []*yaml.Node
	if at != nil && at.Kind == yaml.SequenceNode {
		out, before = new(*at), slices.Clone(at.Content)
		out.Content = nil
	}
	for _, element := range value {
		var from *yaml.Node
		if i := r.closest(before, element); i >= 0 {
			from = before[i]
			before = slices.Delete(before, i, i+1)
		}
		out.Content = append(out.Content, r.node(from, element))
	}
	return laidOut(out)
}

// closest is the index of the node that has the most in common with value, or -1 when none has anything.
func (r *reshaper) closest(nodes []*yaml.Node, value any) int {
	best, most := -1, 0
	for i, n := range nodes {
		if shared := common(r.value[n], value); shared > most {
			best, most = i, shared
		}
	}
	return best
}

// common is how many words and numbers two values both have, wherever in them these stand.
func common(a, b any) int {
	count, shared := map[string]int{}, 0
	for _, word := range words(a) {
		count[word]++
	}
	for _, word := range words(b) {
		if count[word] > 0 {
			count[word]--
			shared++
		}
	}
	return shared
}

func words(value any) []string {
	var out []string
	switch value := value.(type) {
	case map[string]any:
		for _, inner := range value {
			out = append(out, words(inner)...)
		}
	case []any:
		for _, inner := range value {
			out = append(out, words(inner)...)
		}
	default:
		out = append(out, text(value))
	}
	return out
}

func (r *reshaper) mapping(at *yaml.Node, value map[string]any) *yaml.Node {
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	left := maps.Clone(value) // the fields that have no place yet
	add := func(key, old *yaml.Node, name string) {
		named := *key
		named.Value = name
		out.Content = append(out.Content, &named, r.node(old, value[name]))
		delete(left, name)
	}
	unnamed := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str"}
	switch {
	case at != nil && at.Kind == yaml.MappingNode:
		out = new(*at)
		out.Content = nil
		r.fields(at, left, add)
	case at != nil: // a value that has fields around it now: it is one of them, or one without a comment
		for _, name := range slices.Sorted(maps.Keys(left)) {
			if text(left[name]) == text(r.value[at]) {
				add(unnamed, at, name)
				break
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(left)) {
		add(unnamed, nil, name)
	}
	return laidOut(out)
}

// laidOut is the mapping or list n, on lines of its own when something in it is.
func laidOut(n *yaml.Node) *yaml.Node {
	if slices.ContainsFunc(n.Content, func(c *yaml.Node) bool { return len(c.Content) > 0 && c.Style&yaml.FlowStyle == 0 }) {
		n.Style &^= yaml.FlowStyle
	}
	return n
}

// fields adds the fields that come from those of the mapping at, in the order of at, of left, which have no place yet.
func (r *reshaper) fields(at *yaml.Node, left map[string]any, add func(key, old *yaml.Node, name string)) {
	for i := 0; i+1 < len(at.Content); i += 2 {
		key, old := at.Content[i], at.Content[i+1]
		if inner := r.opened(key, old, left); inner != nil {
			r.fields(inner, left, add)
			continue
		}
		name := key.Value
		if _, stays := left[name]; !stays {
			if name = r.renamed(at, old, left); name == "" {
				continue
			}
		}
		add(key, old, name)
	}
}

// opened is the mapping under key when its fields stand where key stood, with the comment above key on the first of
// them. That is so when its fields have more in common with those of their names there than with the value of key.
func (r *reshaper) opened(key, old *yaml.Node, left map[string]any) *yaml.Node {
	if old.Kind != yaml.MappingNode {
		return nil
	}
	stand := 0
	for i := 0; i < len(old.Content); i += 2 {
		if field, ok := left[old.Content[i].Value]; ok {
			stand += common(r.value[old.Content[i+1]], field)
		}
	}
	if under, ok := left[key.Value]; stand == 0 || ok && stand <= common(r.value[old], under) {
		return nil
	}
	inner := new(*old)
	inner.Content = slices.Clone(old.Content)
	inner.Content[0] = new(*old.Content[0])
	inner.Content[0].HeadComment = strings.Trim(key.HeadComment+"\n"+inner.Content[0].HeadComment, "\n")
	return inner
}

// renamed is the field without a place that has the most in common with old, of those that no key of at names, or "".
func (r *reshaper) renamed(at, old *yaml.Node, left map[string]any) string {
	to, most := "", 0
	for _, name := range slices.Sorted(maps.Keys(left)) {
		if shared := common(r.value[old], left[name]); keyIndex(at, name) < 0 && shared > most {
			to, most = name, shared
		}
	}
	return to
}
