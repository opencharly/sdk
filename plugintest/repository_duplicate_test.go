package plugintest

import (
	"strings"
	"testing"
)

func TestRepositoryRefusesDuplicateMappings(t *testing.T) {
	const manifest = "repo: example/plugin-probe\nplugin-probe:\n  module: example.com/probe\n  provide:\n    verb: {probe: {}}\n"
	const reply = `{"module":"example.com/probe","method":{"verb":{"probe":[]}}}`
	cases := []struct {
		name, doc string
		valid     bool
	}{
		{"unique", manifest, true},
		{"duplicate_root", manifest + "repo: example/plugin-probe\n", false},
		{"duplicate_node", manifest + "plugin-probe:\n  module: example.com/probe\n", false},
		{"duplicate_nested", "repo: example/plugin-probe\nplugin-probe:\n  module: example.com/probe\n  module: example.com/probe\n  provide:\n    verb: {probe: {}}\n", false},
		{"split_mapping", "repo: example/plugin-probe\nplugin-probe:\n  module: example.com/probe\n  provide:\n    verb: {probe: {}}\n  provide:\n    verb: {probe: {}}\n", false},
		{"duplicate_in_unrelated_node", manifest + "other:\n  description: hi\n  description: hi\n", false},
		{"duplicate_in_sequence", manifest + "other: [{x: 1, x: 1}]\n", false},
		{"duplicate_explicit_string_key", manifest + "other: {!!str x: 1, x: 1}\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := sameAsDescribe([]byte(c.doc), []byte(reply))
			if (err == nil) != c.valid || (!c.valid && !strings.Contains(err.Error(), "already defined")) {
				t.Errorf("want valid=%v, got %v", c.valid, err)
			}
		})
	}
}

func TestRepositoryProjectionRejectsMalformedPluginNode(t *testing.T) {
	const reply = `{"module":"example.com/probe","method":{"verb":{"probe":[]}}}`
	const stub = "plugin-probe: {module: example.com/probe, provide: {verb: {probe: {}}}}\n"
	for _, c := range []struct{ name, doc, want string }{
		{"second_node", stub + "plugin-other: {module: example.com/probe, provide: {verb: {probe: {}}}}\n", "more than one"},
		{"scalar_node", "plugin-probe: no\n", "is not a mapping"},
		{"non_string_module", "plugin-probe: {module: 123, provide: {verb: {probe: {}}}}\n", "module is not a string"},
		{"scalar_provide", "plugin-probe: {module: example.com/probe, provide: nope}\n", "provide is not a mapping"},
		{"scalar_role", "plugin-probe: {module: example.com/probe, provide: {verb: nope}}\n", "provide.verb is not a mapping"},
		{"scalar_word", "plugin-probe: {module: example.com/probe, provide: {verb: {probe: 1}}}\n", "provide.verb.probe is not a mapping"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := sameAsDescribe([]byte(c.doc), []byte(reply))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("want %q, got %v", c.want, err)
			}
		})
	}
}

func TestRepositoryRefusesNullProjection(t *testing.T) {
	const module = "example.com/probe"
	for _, c := range []struct{ name, doc, reply, want string }{
		{"null_module", "plugin-probe: {module: null, provide: {verb: {probe: {}}}}", `{"module":"","method":{"verb":{"probe":[]}}}`, "module is not a string"},
		{"null_provide", "plugin-probe: {module: " + module + ", provide: null}", `{"module":"example.com/probe","method":{}}`, "provide is not a mapping"},
		{"null_role", "plugin-probe: {module: " + module + ", provide: {verb: null}}", `{"module":"example.com/probe","method":{"verb":{}}}`, "provide.verb is not a mapping"},
		{"null_word", "plugin-probe: {module: " + module + ", provide: {verb: {probe: null}}}", `{"module":"example.com/probe","method":{"verb":{"probe":[]}}}`, "provide.verb.probe is not a mapping"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := sameAsDescribe([]byte(c.doc), []byte(c.reply))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("want %q, got %v", c.want, err)
			}
		})
	}
}
