package plugintest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/encoding/yaml"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/schemacompose"
	"github.com/opencharly/spec/schemaparams"
)

// Repository checks what a plugin's repository says about the plugin twice. Its charly.yml names the
// module and the words that the running plugin describes, because core starts a plugin only when the
// two agree (D-PROTO-5). Its cue.mod/module.cue names the version of spec that go.mod links: nothing
// reads the version there (D-SCH-8), so it could only mislead. It runs in the repository's root.
func Repository(t testing.TB, plugin pb.CharlyClient) {
	t.Helper()
	reply, err := plugin.Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sameAsDescribe(read(t, "charly.yml"), reply.GetDescribe()); err != nil {
		t.Error(err)
	}
	if err := sameSpec(read(t, "go.mod"), read(t, "cue.mod/module.cue")); err != nil {
		t.Error(err)
	}
}

// Schema checks which values each definition of the plugin's schema takes. A value is JSON or CUE, and says
// true when its definition takes it. It runs in the repository's root, beside cue.mod and schema.
func Schema(t testing.TB, taken map[string]map[string]bool) {
	t.Helper()
	ctx := cuecontext.New()
	module, err := schemacompose.ServedSchema(ctx, os.DirFS("."), "schema")
	if err != nil {
		t.Fatal(err)
	}
	for definition, values := range taken {
		def := module.LookupPath(cue.ParsePath(definition))
		if err := def.Err(); err != nil {
			t.Fatal(err)
		}
		for text, want := range values {
			value := ctx.CompileString(text)
			if err := value.Err(); err != nil {
				t.Fatalf("%s: %v", text, err)
			}
			if err := def.Unify(value).Validate(cue.Concrete(true)); (err == nil) != want {
				t.Errorf("%s %s: %v, want taken=%v", definition, text, err, want)
			}
		}
	}
}

// Params checks that the Go types in file are what the CUE package in the directory schema generates,
// in the package of the test. With update it writes them. A test that calls it stands beside the types
// and not beside the plugin's code, so that it runs while that code does not compile with a changed type.
func Params(t testing.TB, schema, file string, update bool) {
	t.Helper()
	generated, err := schemaparams.Generate(schema, "params")
	if err != nil {
		t.Fatal(err)
	}
	if update {
		if err := os.WriteFile(file, generated, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(generated, read(t, file)) {
		t.Errorf("%s is not what the schema generates; run: go test ./params -update", file)
	}
}

// served is what a plugin serves: its module, and its words by role.
type served struct {
	Module string
	Word   map[string]map[string]bool
}

func words[V any](byRole map[string]map[string]V) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for role, m := range byRole {
		out[role] = map[string]bool{}
		for word := range m {
			out[role][word] = true
		}
	}
	return out
}

// sameAsDescribe holds the plugin's node of a manifest against its reply to `describe`.
func sameAsDescribe(manifest, describe []byte) error {
	file, err := yaml.Extract("charly.yml", manifest)
	if err != nil {
		return err
	}
	fields, err := cuecontext.New().BuildFile(file).Fields()
	if err != nil {
		return err
	}
	var node struct {
		Module  string                               `json:"module"`
		Provide map[string]map[string]map[string]any `json:"provide"`
	}
	found := false
	for fields.Next() {
		if !strings.HasPrefix(fields.Selector().Unquoted(), "plugin-") {
			continue
		}
		if err := fields.Value().Decode(&node); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return fmt.Errorf("charly.yml has no node of the plugin")
	}
	var reply struct {
		Module string                         `json:"module"`
		Method map[string]map[string][]string `json:"method"`
	}
	if err := json.Unmarshal(describe, &reply); err != nil {
		return err
	}
	says, want := served{reply.Module, words(reply.Method)}, served{node.Module, words(node.Provide)}
	if !reflect.DeepEqual(says, want) {
		return fmt.Errorf("the plugin describes %v, and charly.yml says %v", says, want)
	}
	return nil
}

var (
	linkedSpec = regexp.MustCompile(`github\.com/opencharly/spec (v\S+)`)
	namedSpec  = regexp.MustCompile(`"github\.com/opencharly/spec@v0": v: "(v[^"]+)"`)
)

// sameSpec holds the version of spec that go.mod links against the one the CUE module names.
func sameSpec(gomod, cuemod []byte) error {
	linked, named := linkedSpec.FindSubmatch(gomod), namedSpec.FindSubmatch(cuemod)
	if linked == nil || named == nil || !bytes.Equal(linked[1], named[1]) {
		return fmt.Errorf("go.mod links spec %q, and cue.mod/module.cue names %q", linked, named)
	}
	return nil
}

func read(t testing.TB, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
