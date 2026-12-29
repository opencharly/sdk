package yamledit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Edit applies edit to the root mapping of one YAML document and returns the document with only
// the changed entries written anew: every other byte, blank lines, comments, quotes and indentation
// included, stays as it was. What it returns has exactly the values edit made, or it is an error. A
// comment is written where edit puts it with a key: above a new key, or above and below a key that takes
// the place of another. Where a key keeps its place and its value, so does each comment around it.
func Edit(data []byte, edit func(root *yaml.Node) error) ([]byte, error) {
	before, err := documentRoot(data)
	if err != nil {
		return nil, err
	}
	after, err := documentRoot(data)
	if err != nil {
		return nil, err
	}
	if err := edit(after); err != nil {
		return nil, err
	}
	s := newSplicer(data, before)
	if len(before.Content) == 0 || before.Style&yaml.FlowStyle != 0 {
		err = s.document(before, after)
	} else {
		err = s.mapping(before, after, len(data))
	}
	if err != nil {
		return nil, err
	}
	out := s.apply()
	got, err := documentRoot(out)
	if err != nil {
		return nil, fmt.Errorf("the changed document does not read back: %w", err)
	}
	if !sameValue(got, after) {
		return nil, errors.New("this change cannot be written without rewriting other parts of the document")
	}
	return out, nil
}

// documentRoot reads the one document of data; a document without content is an empty mapping.
func documentRoot(data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, second yaml.Node
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}
	if err := dec.Decode(&second); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("the file has more than one YAML document")
	}
	var plain any
	if err := doc.Decode(&plain); err != nil { // the tree itself holds a key that is written twice
		return nil, err
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.ShortTag() == "!!null" {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("the document is not a mapping")
	}
	return root, nil
}

type splice struct {
	from, to int
	text     string
}

type splicer struct {
	data    []byte
	line    []int // the offset each line starts at
	indent  int   // of a mapping in a mapping
	compact bool  // a sequence in a mapping starts at the column of its key
	splices []splice
}

func newSplicer(data []byte, root *yaml.Node) *splicer {
	s := &splicer{data: data, line: []int{0}, indent: 2}
	for i, b := range data {
		if b == '\n' {
			s.line = append(s.line, i+1)
		}
	}
	var mapping, sequence bool
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode && n.Style&yaml.FlowStyle == 0 {
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				if len(v.Content) == 0 || v.Style&yaml.FlowStyle != 0 || v.Line == k.Line {
					continue
				}
				if v.Kind == yaml.MappingNode && !mapping {
					s.indent, mapping = v.Column-k.Column, true
				}
				if v.Kind == yaml.SequenceNode && !sequence {
					s.compact, sequence = v.Column == k.Column, true
				}
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(root)
	return s
}

// mapping splices the entries of the block mapping before that differ in after. end is the offset the
// mapping's lines end at.
func (s *splicer) mapping(before, after *yaml.Node, end int) error {
	column := before.Content[0].Column
	insert := s.head(before.Content[0]) // where the next new entry goes
	b := 0
	for a := 0; a+1 < len(after.Content); a += 2 {
		key, value := after.Content[a], after.Content[a+1]
		at := keyIndex(before, key.Value)
		if at < 0 {
			text, err := s.entry(key, value, before, nil, column)
			if err != nil {
				return err
			}
			if b < len(before.Content) && keyIndex(after, before.Content[b].Value) < 0 { // it takes the place of one that goes
				from, to := s.head(before.Content[b]), s.valueEnd(before.Content[b], s.next(before, b, end))
				s.put(from, s.beforeLostComments(before.Content[b+1], from, to), text)
				insert = to
				b += 2
				continue
			}
			s.put(insert, insert, text)
			continue
		}
		if at < b {
			return fmt.Errorf("the entry %q changed its place", key.Value)
		}
		for ; b < at; b += 2 {
			s.remove(before, b, end)
		}
		next := s.next(before, b, end)
		from, to := s.start(before.Content[b]), s.valueEnd(before.Content[b], next)
		if err := s.value(before, b, key, value, from, to, next); err != nil {
			return err
		}
		insert = to
		b += 2
	}
	for ; b < len(before.Content); b += 2 {
		s.remove(before, b, end)
	}
	return nil
}

// value splices the entry i of the mapping in, whose lines are from to to, where after differs from its value.
func (s *splicer) value(in *yaml.Node, i int, key, after *yaml.Node, from, to, next int) error {
	oldKey, before := in.Content[i], in.Content[i+1]
	if same(before, after) {
		return nil
	}
	block := before.Line > oldKey.Line && len(before.Content) > 0 && len(after.Content) > 0 &&
		before.Style == after.Style && before.Style&yaml.FlowStyle == 0 && before.Kind == after.Kind &&
		before.Tag == after.Tag && before.Anchor == after.Anchor
	if block && before.Kind == yaml.MappingNode {
		return s.mapping(before, after, next)
	}
	if n := len(before.Content); block && before.Kind == yaml.SequenceNode && len(after.Content) > n &&
		slices.EqualFunc(before.Content, after.Content[:n], same) {
		text, err := s.render(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: after.Content[n:]}, before.Column)
		if err != nil {
			return err
		}
		s.put(to, to, text)
		return nil
	}
	if key.HeadComment != "" && key.HeadComment != oldKey.HeadComment {
		from = s.head(oldKey) // it is another key of the same name, and its comment takes the place of the old one
	}
	text, err := s.entry(key, after, in, oldKey, oldKey.Column)
	if err != nil {
		return err
	}
	s.put(from, s.beforeLostComments(before, from, to), text)
	return nil
}

func (s *splicer) remove(m *yaml.Node, i, end int) {
	key := m.Content[i]
	s.put(s.head(key), s.valueEnd(key, s.next(m, i, end)), "")
}

// head is the offset of the first line of an entry: the comment above a key is about its entry.
func (s *splicer) head(key *yaml.Node) int {
	first := key.Line
	for first > 1 && key.HeadComment != "" && s.isComment(first-1) {
		first--
	}
	return s.line[first-1]
}

func (s *splicer) isComment(line int) bool {
	return strings.HasPrefix(strings.TrimLeft(s.text(line), " \t"), "#")
}

// next is the offset of the line after the lines of the entry i of m, comments of its successor included.
func (s *splicer) next(m *yaml.Node, i, end int) int {
	if i+2 < len(m.Content) {
		return s.start(m.Content[i+2])
	}
	return end
}

func (s *splicer) start(key *yaml.Node) int { return s.line[key.Line-1] }

// valueEnd is the offset after the last line of an entry's value: blank lines and the comments that
// are not indented below the key belong to what follows.
func (s *splicer) valueEnd(key *yaml.Node, next int) int {
	last := key.Line
	for l := last + 1; l <= len(s.line) && s.line[l-1] < next; l++ {
		if text := s.text(l); strings.TrimSpace(text) == "" || s.isComment(l) && indentation(text) < key.Column {
			continue
		}
		last = l
	}
	return s.lineEnd(last)
}

// beforeLostComments is the offset before the comments at the end of the lines from to to that the
// tree of the value does not hold: rendering the value loses them, so they stay where they are.
func (s *splicer) beforeLostComments(value *yaml.Node, from, to int) int {
	last := value
	for len(last.Content) > 0 && last.Style&yaml.FlowStyle == 0 {
		last = last.Content[len(last.Content)-1]
	}
	text := 0 // the indentation of a block scalar at the end, whose lines are no comments
	if last.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		for l := last.Line + 1; text == 0 && l <= len(s.line); l++ {
			if line := s.text(l); strings.TrimSpace(line) != "" {
				text = indentation(line)
			}
		}
	}
	l, _ := slices.BinarySearch(s.line, to) // the lines before to are 1 to l
	for ; l > 1 && s.line[l-1] > from; l-- {
		line := s.text(l)
		if comment := strings.TrimSpace(line); comment != "" &&
			(!s.isComment(l) || text > 0 && indentation(line) >= text || holdsComment(value, comment)) {
			break
		}
	}
	return s.lineEnd(l)
}

func (s *splicer) text(l int) string { return string(s.data[s.line[l-1]:s.lineEnd(l)]) }

func indentation(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

func holdsComment(n *yaml.Node, comment string) bool {
	for _, c := range []string{n.HeadComment, n.LineComment, n.FootComment} {
		if slices.Contains(strings.Split(c, "\n"), comment) {
			return true
		}
	}
	return slices.ContainsFunc(n.Content, func(c *yaml.Node) bool { return holdsComment(c, comment) })
}

func (s *splicer) lineEnd(l int) int {
	if l < len(s.line) {
		return s.line[l]
	}
	return len(s.data)
}

// entry renders `key: value` at column for the mapping in of the document, in the place of the key old or as a new one.
// The comment above old, and the one below a key of in, stand in the document already and are not written.
func (s *splicer) entry(key, value, in, old *yaml.Node, column int) (string, error) {
	k := *key
	if old != nil && k.HeadComment == old.HeadComment {
		k.HeadComment = ""
	}
	for i := 0; i < len(in.Content); i += 2 {
		if k.FootComment == in.Content[i].FootComment {
			k.FootComment = ""
		}
	}
	return s.render(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{&k, value}}, column)
}

func (s *splicer) render(n *yaml.Node, column int) (string, error) {
	out, err := yaml.Dump(clone(n), yaml.WithV3Defaults(), yaml.WithIndent(s.indent), yaml.WithCompactSeqIndent(s.compact), yaml.WithLineWidth(-1))
	if err != nil {
		return "", err
	}
	pad := strings.Repeat(" ", column-1)
	var b strings.Builder
	for l := range strings.Lines(string(out)) {
		if l != "\n" {
			b.WriteString(pad)
		}
		b.WriteString(l)
	}
	return b.String(), nil
}

// document renders a document that has no block mapping to keep.
func (s *splicer) document(before, after *yaml.Node) error {
	if same(before, after) {
		return nil
	}
	root := *after
	root.HeadComment, root.FootComment = "", "" // they stay in the document
	text, err := s.render(&root, 1)
	if err != nil {
		return err
	}
	from, to := len(s.data), len(s.data)
	if before.Line > 0 {
		from, to = s.start(before), s.valueEnd(before, to)
	}
	s.put(from, to, text)
	return nil
}

func (s *splicer) put(from, to int, text string) {
	if text != "" && from > 0 && s.data[from-1] != '\n' {
		text = "\n" + text
	}
	s.splices = append(s.splices, splice{from, to, text})
}

func (s *splicer) apply() []byte {
	var out bytes.Buffer
	at := 0
	for _, p := range s.splices {
		out.Write(s.data[at:p.from])
		out.WriteString(p.text)
		at = p.to
	}
	out.Write(s.data[at:])
	return out.Bytes()
}

// clone copies a tree: yaml.Dump removes the tags of the nodes it is given.
func clone(n *yaml.Node) *yaml.Node {
	c := *n
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		c.Content[i] = clone(child)
	}
	return &c
}

func keyIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func same(a, b *yaml.Node) bool {
	return a.Style == b.Style && a.Anchor == b.Anchor && a.HeadComment == b.HeadComment &&
		a.LineComment == b.LineComment && a.FootComment == b.FootComment && equal(a, b, same)
}

func sameValue(a, b *yaml.Node) bool { return equal(a, b, sameValue) }

func equal(a, b *yaml.Node, content func(a, b *yaml.Node) bool) bool {
	return a.Kind == b.Kind && a.ShortTag() == b.ShortTag() && a.Value == b.Value &&
		slices.EqualFunc(a.Content, b.Content, content)
}

// LostComments is every line of a comment that the document before has more often than after.
func LostComments(before, after []byte) ([]string, error) {
	kept, err := commentLines(after)
	if err != nil {
		return nil, err
	}
	had, err := commentLines(before)
	if err != nil {
		return nil, err
	}
	var lost []string
	for _, line := range had {
		if i := slices.Index(kept, line); i >= 0 {
			kept = slices.Delete(kept, i, i+1)
		} else {
			lost = append(lost, line)
		}
	}
	return lost, nil
}

// commentLines are the lines of the comments of a document, in its order.
func commentLines(data []byte) ([]string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var lines []string
	add := func(comment string) {
		for line := range strings.SplitSeq(comment, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}
	}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		add(n.HeadComment)
		add(n.LineComment)
		for _, child := range n.Content {
			walk(child)
		}
		add(n.FootComment)
	}
	walk(&doc)
	return lines, nil
}
