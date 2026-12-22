package deploykit

// need_union_empty_test.go — the union of needs keeps what an author wrote: `gpu: {}` asks for any
// vendor (D-HW-9), so it is no absent need, and the box's entry stays when a candy names it too.

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

func yamlNeed(t *testing.T, text string) spec.Need {
	t.Helper()
	var need spec.Need
	if err := yaml.Unmarshal([]byte(text), &need); err != nil {
		t.Fatal(err)
	}
	return need
}

func TestUnionNeed(t *testing.T) {
	for _, tc := range []struct{ name, box, candy, want string }{
		{"nothing", ``, ``, `null`},
		{"a candy's empty type", ``, `gpu: {}`, `{"gpu":{}}`},
		{"the box's empty type", `gpu: {}`, ``, `{"gpu":{}}`},
		{"an empty type and an entry", `gpu: {}`, `gpu: {amd: {}}`, `{"gpu":{"amd":{}}}`},
		{"two entries of a type", `gpu: {amd: {memory: 8G}}`, `gpu: {nvidia: {memory: 4G}}`, `{"gpu":{"amd":{"memory":"8G"},"nvidia":{"memory":"4G"}}}`},
		{"one entry twice", `gpu: {amd: {memory: 8G}}`, `gpu: {amd: {memory: 4G, exclusive: true}}`, `{"gpu":{"amd":{"memory":"8G"}}}`},
		{"a type without a value in the box", `gpu: `, `gpu: {amd: {memory: 8G}}`, `{"gpu":{"amd":{"memory":"8G"}}}`},
		{"a type without a value in the candy", `gpu: {amd: {memory: 8G}}`, `gpu: `, `{"gpu":{"amd":{"memory":"8G"}}}`},
		{"a type a plugin defines", `lamp: {desk: {watt: 5}}`, `lamp: {floor: {}}`, `{"lamp":{"desk":{"watt":5},"floor":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			box, candy := yamlNeed(t, tc.box), yamlNeed(t, tc.candy)
			before := []string{asJSON(t, box), asJSON(t, candy)}
			got := unionNeed(box, candy)
			if asJSON(t, got) != tc.want {
				t.Errorf("unionNeed = %s, want %s", asJSON(t, got), tc.want)
			}
			// Writing into the result reaches neither argument.
			for word, entries := range got {
				entries.(map[string]any)["added"] = true
				got[word] = nil
			}
			if after := []string{asJSON(t, box), asJSON(t, candy)}; after[0] != before[0] || after[1] != before[1] {
				t.Errorf("the arguments became %v, were %v", after, before)
			}
		})
	}
}

// A need read from a label is JSON and an authored one is YAML; their nested maps differ in type.
func TestUnionNeedOfTwoDecoders(t *testing.T) {
	var label spec.Need
	if err := json.Unmarshal([]byte(`{"gpu":{"amd":{"memory":"8G"}}}`), &label); err != nil {
		t.Fatal(err)
	}
	want := `{"gpu":{"amd":{"memory":"8G"},"nvidia":{}}}`
	if got := asJSON(t, unionNeed(label, yamlNeed(t, `gpu: {nvidia: {}}`))); got != want {
		t.Errorf("unionNeed = %s, want %s", got, want)
	}
}

func asJSON(t *testing.T, need spec.Need) string {
	t.Helper()
	out, err := json.Marshal(need)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
