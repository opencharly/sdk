package yamledit

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// TestAValueComesBackAsTheDocumentWroteIt puts a value, as a program that knows nothing of YAML answers it, in the place
// of the node `x`.
func TestAValueComesBackAsTheDocumentWroteIt(t *testing.T) {
	for name, c := range map[string]struct{ in, value, want string }{
		"the same value": {
			"x: {b: 'one',   a: 0x10} # behind\n", `{"a": 16, "b": "one"}`,
			"x: {b: 'one',   a: 0x10} # behind\n",
		},
		"a field with another name": {
			"x:\n  # above\n  plan: [a] # behind\n  # below\n\n  z: 1\n", `{"step": ["a"], "z": 1}`,
			"x:\n  # above\n  step: [a] # behind\n  # below\n\n  z: 1\n",
		},
		"another name goes to the field that has the most of it": {
			"x:\n  # the lot\n  c: [1, 2, 3]\n  # one\n  d: [4]\n", `{"p": [4, 5], "q": [1, 2, 9]}`,
			"x:\n  # the lot\n  q: [1, 2, 9]\n  # one\n  p: [4, 5]\n",
		},
		"a name that stands already is not taken": {
			"x:\n  a: 7\n  b: 7\n", `{"b": 7}`,
			"x:\n  b: 7\n",
		},
		"fields without what was around them": {
			"x:\n  # around\n  candy:\n    # first\n    tell: hi # so\n    # second\n    also: [1]\n    # last\n\ny: 1\n", `{"tell": "hi", "also": [1]}`,
			"x:\n  # around\n  # first\n  tell: hi # so\n  # second\n  also: [1]\n  # last\n\ny: 1\n",
		},
		"what was around them has the name of one of them": {
			"x:\n  # around\n  candy:\n    tell: hi\n    # the names\n    candy:\n      - a\n      - b # the best\n      # and no more\n", `{"candy": ["a", "b"], "tell": "hi"}`,
			"x:\n  # around\n  tell: hi\n  # the names\n  candy:\n    - a\n    - b # the best\n    # and no more\n",
		},
		"fields that stay under a name which stands around them too": {
			"x:\n  in: {a: 1, b: 2, c: 3} # inner\n  a: 1\n", `{"a": 1, "in": {"a": 1, "b": 2, "c": 4}}`,
			"x:\n  in: {a: 1, b: 2, c: 4} # inner\n  a: 1\n",
		},
		"a value with a field around it": {
			"x:\n  # twice\n  width: 80 # in cm\n  z: 1\n", `{"size": {"unit": "cm", "width": 80}, "z": 1}`,
			"x:\n  # twice\n  size:\n    width: 80 # in cm\n    unit: cm\n  z: 1\n",
		},
		"a part that stands somewhere else now": {
			"x:\n  arch:\n    b: 1 # one\n    a: 2\n  z: {k: 1}\n", `{"z": {"k": 1, "arch": {"a": 2, "b": 1}}}`,
			"x:\n  z:\n    k: 1\n    arch:\n      b: 1 # one\n      a: 2\n",
		},
		"each of two equal parts has one place": {
			"x:\n  p:\n    a: 1 # one\n  q:\n    a: 1 # two\n", `{"r": [{"a": 1}, {"a": 1}, {"a": 1}]}`,
			"x:\n  r:\n    - a: 1 # one\n    - a: 1 # two\n    - a: 1\n",
		},
		"each of two equal elements, too": {
			"x:\n  - a: 1 # one\n  - a: 1 # two\n", `[{"b": 1}, {"b": 1}]`,
			"x:\n  - b: 1 # one\n  - b: 1 # two\n",
		},
		"a word that stands more often is no more alike": {
			"x:\n  c: [1, 2, 3] # about c\n", `{"p": [1, 1, 1, 1], "q": [1, 2, 9]}`,
			"x:\n  q: [1, 2, 9] # about c\n  p:\n    - 1\n    - 1\n    - 1\n    - 1\n",
		},
		"a comment is about one value": {
			"x:\n  width: 80 # in cm\n  z: 1 # last\n", `{"width": {"a": 80, "b": 80}, "y": 1, "z": 2}`,
			"x:\n  width:\n    a: 80 # in cm\n    b: 80\n  z: 2 # last\n  y: 1\n",
		},
		"what was around the fields gives its name to nothing": {
			"x:\n  # around\n  candy:\n    tell: hi\n    also: [1]\n", `{"tell": "hi", "also": [1], "more": "hi"}`,
			"x:\n  # around\n  tell: hi\n  also: [1]\n  more: hi\n",
		},
		"the words of a list are no fields": {
			"x:\n  a: [b]\n  b: 1\n", `{"a": ["c"], "b": 1}`,
			"x:\n  a: [c]\n  b: 1\n",
		},
		"the elements of a list": {
			"x:\n  # the paint\n  - {exists: yes, file: /a}\n  - gone # why\n  # the door\n  - {exists: yes, file: /b}\n", `[{"file": "/b", "present": "yes"}, "new", {"file": "/a", "present": "yes"}]`,
			"x:\n  # the door\n  - {present: yes, file: /b}\n  - new\n  # the paint\n  - {present: yes, file: /a}\n",
		},
		"new fields are in the order of their names": {
			"x: {}\n", `{"c": 1, "a": {"e": [], "d": null}, "b": true}`,
			"x:\n  a:\n    d: null\n    e: []\n  b: true\n  c: 1\n",
		},
		"words that look like something else": {
			"x: {a: 1}\n", `{"b": "80", "c": 80, "d": "yes", "e": 1.5, "f": 12345678901234567890, "g": "", "h": "2026-12-28"}`,
			"x: {b: \"80\", c: 80, d: \"yes\", e: 1.5, f: 12345678901234567890, g: \"\", h: \"2026-12-28\"}\n",
		},
		"a date is text": {
			"x:\n  day: 2026-12-28 # Monday\n  z: 1\n", `{"on": "2026-12-28", "z": 1}`,
			"x:\n  on: 2026-12-28 # Monday\n  z: 1\n",
		},
		"another word keeps the comment": {
			"x:\n  # above\n  a: one # behind\n", `{"a": "two"}`,
			"x:\n  # above\n  a: two # behind\n",
		},
		"an alias": {
			"y: &y [1, 2]\nx:\n  a: *y # as y\n  b: 1\n", `{"c": [1, 2], "b": 1}`,
			"y: &y [1, 2]\nx:\n  c: *y # as y\n  b: 1\n",
		},
		"no mapping any more": {"x:\n  a: 1\n", `["a", 1]`, "x:\n  - a\n  - 1\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var value any
			if err := json.Unmarshal([]byte(c.value), &value); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(c.value, "12345678901234567890") {
				value.(map[string]any)["f"] = json.Number("12345678901234567890")
			}
			got, err := Edit([]byte(c.in), func(root *yaml.Node) error {
				i := keyIndex(root, "x") + 1
				before := clone(root.Content[i])
				n, err := Reshape(root.Content[i], value)
				if !reflect.DeepEqual(clone(root.Content[i]), before) {
					t.Error("the old value is changed")
				}
				root.Content[i] = n
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestAValueThatIsNoneIsRefused(t *testing.T) {
	if n, err := Reshape(&yaml.Node{Kind: yaml.MappingNode}, func() {}); err == nil {
		t.Errorf("got %v", n)
	}
	if n, err := Reshape(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("a"), {Kind: yaml.ScalarNode, Tag: "!!int", Value: "one"}}}, "b"); err == nil {
		t.Errorf("got %v", n)
	}
}

func TestLostComments(t *testing.T) {
	const before = "# file\n\n# above a\n# and more\na: 1 # so\n# twice\nb:\n  # twice\n  - 2\n  # below\nc: 3\n"
	for after, want := range map[string][]string{
		before:        nil,
		"b:\n  - 2\n": {"# file", "# above a", "# and more", "# so", "# twice", "# twice", "# below"},
		"# file\n\n# above a\n# and more\na: 1 # so\n# twice\nb: 2\n": {"# twice", "# below"},
	} {
		if got, err := LostComments([]byte(before), []byte(after)); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q, %v; want %q", after, got, err, want)
		}
	}
	for _, c := range [][2]string{{"a: [", "a: 1"}, {"a: 1", "a: ["}} {
		if got, err := LostComments([]byte(c[0]), []byte(c[1])); err == nil {
			t.Errorf("%q: %q and no error", c, got)
		}
	}
}
