package yamledit

import (
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func scalar(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func child(n *yaml.Node, key string) *yaml.Node { return n.Content[keyIndex(n, key)+1] }

func TestEditWritesWhatTheEditDid(t *testing.T) {
	add := func(path ...string) func(*yaml.Node) error {
		return func(n *yaml.Node) error {
			for _, key := range path {
				n = child(n, key)
			}
			n.Content = append(n.Content, scalar("new"))
			return nil
		}
	}
	first := func(key string) func(*yaml.Node) error {
		return func(n *yaml.Node) error {
			n = child(n, key)
			n.Content = append([]*yaml.Node{scalar("new")}, n.Content...)
			return nil
		}
	}
	rename := func(i int) func(*yaml.Node) error {
		return func(n *yaml.Node) error {
			n.Content[i].Value = "z"
			return nil
		}
	}
	remove := func(i int) func(*yaml.Node) error {
		return func(n *yaml.Node) error {
			n.Content = append(n.Content[:i:i], n.Content[i+2:]...)
			return nil
		}
	}
	for name, c := range map[string]struct {
		in   string
		edit func(*yaml.Node) error
		want string
	}{
		"an entry of a list at the column of its key":                    {"a:\n- x # one\n\n# after\nb: 1\n", add("a"), "a:\n- x # one\n- new\n\n# after\nb: 1\n"},
		"an entry of an indented list":                                   {"a:\n    - x\nb: 1\n", add("a"), "a:\n    - x\n    - new\nb: 1\n"},
		"an entry of a flow list":                                        {"a: [x,   y]\n\nb: 1\n", add("a"), "a: [x, y, new]\n\nb: 1\n"},
		"a comment behind the last entry of a list that is written anew": {"a:\n  - c: |\n      x\n    # why no more\n\nb: 1\n", first("a"), "a:\n  - new\n  - c: |\n      x\n    # why no more\n\nb: 1\n"},
		"such a comment at the end of the file":                          {"a:\n  - c: |\n      x\n    # why no more\n    # and why\n", first("a"), "a:\n  - new\n  - c: |\n      x\n    # why no more\n    # and why\n"},
		"a comment that the tree gives to the key": {"w:\n  a:\n    - c: 1\n    # why no more\n", func(n *yaml.Node) error {
			return first("a")(child(n, "w"))
		}, "w:\n  a:\n    - new\n    - c: 1\n    # why no more\n"},
		"the comment above a list that is written anew": {"# about a\na: [x]\n", first("a"), "# about a\na: [new, x]\n"},
		"a list at the column of its key, written anew": {"a:\n- x\n", first("a"), "a:\n- new\n- x\n"},
		"a long line in a list that is written anew":    {"a:\n  - word word word word word word word word word word word word word word word word word word word word word word word word word word word word word word end\n", first("a"), "a:\n  - new\n  - word word word word word word word word word word word word word word word word word word word word word word word word word word word word word word end\n"},
		"a comment in a list that is written anew":      {"a:\n  - x\n  # about y\n  - y\n  # why no more\nb: 1\n", first("a"), "a:\n  - new\n  - x\n  # about y\n  - y\n  # why no more\nb: 1\n"},
		"a script that ends with a comment of its own":  {"a:\n  - |\n    x\n    # of the script\nb: 1\n", first("a"), "a:\n  - new\n  - |\n    x\n    # of the script\nb: 1\n"},
		"the last line has no newline":                  {"a:\n  - x", add("a"), "a:\n  - x\n  - new\n"},
		"an entry goes with the comment above it":       {"a: 1\n\n# about b\nb: 2\nc: 3\n", remove(2), "a: 1\n\nc: 3\n"},
		"the last entry goes":                           {"a: 1\nb:\n  c: 2\n", remove(2), "a: 1\n"},
		"nothing changed":                               {"a:   1\n", func(*yaml.Node) error { return nil }, "a:   1\n"},
		"a file with comments only": {"# only this\n", func(n *yaml.Node) error {
			n.Content = append(n.Content, scalar("a"), scalar("x"))
			return nil
		}, "# only this\na: x\n"},
		"a root in flow form": {"{a: 1}\n# after\n", func(n *yaml.Node) error {
			n.Content[1].Value = "2"
			return nil
		}, "{a: 2}\n# after\n"},
		"a key changes its name": {"a: 1\nb: 2\n", func(n *yaml.Node) error {
			n.Content[0].Value = "z"
			return nil
		}, "z: 1\nb: 2\n"},
		"the first key, with a comment above it, changes its name": {"# the file\n\n# about a\n# and more\na: 1 # short\nb: 2\n", rename(0), "# the file\n\n# about a\n# and more\nz: 1 # short\nb: 2\n"},
		"such a key inside another":                                {"w:\n  # about a\n  a: 1\n", func(n *yaml.Node) error { return rename(0)(child(n, "w")) }, "w:\n  # about a\n  z: 1\n"},
		"a key between two others changes its name":                {"a: 1\n\n# about b\nb: 2\n# behind b\n\n# about c\nc: 3\n", rename(2), "a: 1\n\n# about b\nz: 2\n# behind b\n\n# about c\nc: 3\n"},
		"two keys side by side change their names":                 {"# about a\na: 1\n# about b\nb: 2\nc: 3\n", func(n *yaml.Node) error { n.Content[2].Value = "y"; return rename(0)(n) }, "# about a\nz: 1\n# about b\ny: 2\nc: 3\n"},
		"a key of a list, with a comment behind its last entry":    {"a:\n  - c: |\n      x\n  # why no more\n", rename(0), "z:\n  - c: |\n      x\n  # why no more\n"},
		"two new entries in place of one": {"a: 1\n# about b\nb: 2\nc: 3\n", func(n *yaml.Node) error {
			n.Content = slices.Concat(n.Content[:2:2], []*yaml.Node{scalar("x"), scalar("new"), scalar("y"), scalar("new")}, n.Content[4:])
			return nil
		}, "a: 1\nx: new\ny: new\nc: 3\n"},
		"a new entry before the first, which has a comment": {"# about a\na: 1\n", func(n *yaml.Node) error {
			n.Content = append([]*yaml.Node{scalar("new"), scalar("x")}, n.Content...)
			return nil
		}, "new: x\n# about a\na: 1\n"},
		"a new entry that has a comment": {"a: 1\n", func(n *yaml.Node) error {
			key := scalar("b")
			key.HeadComment = "# about b"
			n.Content = append(n.Content, key, scalar("x"))
			return nil
		}, "a: 1\n# about b\nb: x\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Edit([]byte(c.in), c.edit)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestEditRefusesWhatItCannotWrite(t *testing.T) {
	keep := func(*yaml.Node) error { return nil }
	for name, c := range map[string]struct {
		in   string
		edit func(*yaml.Node) error
		want string
	}{
		"two documents": {"a: 1\n---\nb: 2\n", keep, "more than one YAML document"},
		"no mapping":    {"- a\n", keep, "not a mapping"},
		"no YAML":       {"a: [\n", keep, "yaml"},
		"a key twice":   {"a: 1\na: 2\n", keep, "already defined"},
		"entries that move": {"a: 1\nb: 2\n", func(n *yaml.Node) error {
			n.Content = append(n.Content[2:4:4], n.Content[:2]...)
			return nil
		}, "changed its place"},
		"text that ends with the blank lines behind it": {"a: |+\n  x\n\n", func(n *yaml.Node) error {
			n.Content = append(n.Content, scalar("b"), scalar("y"))
			return nil
		}, "cannot be written"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Edit([]byte(c.in), c.edit)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %q and the error %v, want one with %q", got, err, c.want)
			}
		})
	}
}
