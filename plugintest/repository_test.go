package plugintest_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/plugintest"
)

// recorder keeps what a check reports, so that a test can expect a report.
type recorder struct {
	testing.TB
	said []string
}

func (r *recorder) Error(args ...any) { r.said = append(r.said, fmt.Sprint(args...)) }
func (r *recorder) Errorf(format string, args ...any) {
	r.said = append(r.said, fmt.Sprintf(format, args...))
}

const manifest = `repo: example/plugin-probe
plugin-probe:
    description: A plugin.
    module: example.com/probe
    provide:
        verb: {probe: {}}
my-skill:
    skill: {description: Another node.}
`

func TestRepositoryReportsWhatThePluginDoesNotSay(t *testing.T) {
	plugin := plugintest.Start(t, "./testdata/probe", nil)
	right := map[string]string{
		"charly.yml":         manifest,
		"go.mod":             "require (\n\tgithub.com/opencharly/spec v0.1.2\n)\n",
		"cue.mod/module.cue": `deps: "github.com/opencharly/spec@v0": v: "v0.1.2"`,
	}
	for name, c := range map[string]struct{ file, text, want string }{
		"right":          {},
		"another module": {"charly.yml", strings.Replace(manifest, "example.com/probe", "example.com/other", 1), "example.com/other"},
		"a word more":    {"charly.yml", strings.Replace(manifest, "{probe: {}}", "{probe: {}, more: {}}", 1), "more"},
		"another role":   {"charly.yml", strings.Replace(manifest, "verb:", "kind:", 1), "kind"},
		"no plugin":      {"charly.yml", "repo: example/plugin-probe\n", "no node of the plugin"},
		"another spec":   {"cue.mod/module.cue", `deps: "github.com/opencharly/spec@v0": v: "v0.1.3"`, "v0.1.3"},
		"no spec":        {"cue.mod/module.cue", "", "v0.1.2"},
	} {
		t.Run(name, func(t *testing.T) {
			files := maps.Clone(right)
			if c.file != "" {
				files[c.file] = c.text
			}
			t.Chdir(t.TempDir())
			for file, text := range files {
				write(t, file, text)
			}
			r := &recorder{TB: t}
			plugintest.Repository(r, plugin)
			expect(t, r.said, c.want)
		})
	}
}

func TestParamsReportsTypesTheSchemaDoesNotGenerate(t *testing.T) {
	t.Chdir(t.TempDir())
	write(t, "schema/probe.cue", "package schema\n\n#ProbeCheck: {name!: string}\n")
	const file = "types_gen.go"
	write(t, file, "package params\n")

	r := &recorder{TB: t}
	plugintest.Params(r, "schema", file, false)
	expect(t, r.said, "go test ./params -update")

	for _, update := range []bool{true, false} {
		r = &recorder{TB: t}
		plugintest.Params(r, "schema", file, update)
		expect(t, r.said, "")
	}
	if b, err := os.ReadFile(file); err != nil || !strings.Contains(string(b), "type ProbeCheck struct") {
		t.Errorf("the update wrote %q (%v)", b, err)
	}
}

// expect holds the reports against the one that is wanted; an empty want is no report.
func expect(t *testing.T, said []string, want string) {
	t.Helper()
	if want == "" && len(said) == 0 || want != "" && len(said) == 1 && strings.Contains(said[0], want) {
		return
	}
	t.Errorf("reported %q, want %q", said, want)
}

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaReportsEachValueTakenWrongly(t *testing.T) {
	t.Chdir("testdata/kind")
	for name, c := range map[string]struct {
		value string
		taken bool
		want  string
	}{
		"taken":           {`{"description":"d"}`, true, ""},
		"refused":         {`{"description":1}`, false, ""},
		"incomplete":      {`{}`, false, ""},
		"wrongly taken":   {`{"description":"d"}`, false, `#Plain {"description":"d"}: <nil>, want taken=false`},
		"wrongly refused": {`{"port":1}`, true, "want taken=true"},
	} {
		t.Run(name, func(t *testing.T) {
			r := &recorder{TB: t}
			plugintest.Schema(r, map[string]map[string]bool{"#Plain": {c.value: c.taken}})
			expect(t, r.said, c.want)
		})
	}
}
