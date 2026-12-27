package plugintest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/parser"
	"cuelang.org/go/mod/modfile"
	"go.yaml.in/yaml/v4"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/schema"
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
// true when its definition takes it. It also checks that core takes the schema, because CUE says nothing of
// a reference to a definition spec does not have while no value uses it. It runs in the repository's root,
// beside cue.mod and schema.
func Schema(t testing.TB, taken map[string]map[string]bool) {
	t.Helper()
	if err := composes(os.DirFS(".")); err != nil {
		t.Error(err)
		return
	}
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

// composes makes one document schema of spec and the module in tree, as core does with the modules of all
// plugins (D-SCH-8). Core gives each placeholder of spec a shape (D-SCH-12); here each takes any value.
func composes(tree fs.FS) error {
	data, err := fs.ReadFile(tree, "cue.mod/module.cue")
	if err != nil {
		return err
	}
	module, err := modfile.ParseNonStrict(data, "cue.mod/module.cue")
	if err != nil {
		return err
	}
	placeholders, err := schema.FS.ReadFile("placeholder.cue")
	if err != nil {
		return err
	}
	file, err := parser.ParseFile("placeholder.cue", placeholders)
	if err != nil {
		return err
	}
	document := "package document\n"
	for _, decl := range file.Decls {
		if field, ok := decl.(*ast.Field); ok {
			name, _, err := ast.LabelName(field.Label)
			if err != nil {
				return err
			}
			document += name + ": _\n"
		}
	}
	_, err = schemacompose.ComposeDocument(nil, document, map[string]fs.FS{ast.ParseImportPath(module.Module).Path: tree})
	return err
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
	var document map[string]any
	if err := yaml.Unmarshal(manifest, &document); err != nil {
		return err
	}
	var want served
	found := false
	for name, value := range document {
		if !strings.HasPrefix(name, "plugin-") {
			continue
		}
		if found {
			return fmt.Errorf("charly.yml has more than one node of the plugin")
		}
		found = true
		node, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("charly.yml %s is not a mapping", name)
		}
		if module, present := node["module"]; present {
			var ok bool
			want.Module, ok = module.(string)
			if !ok {
				return fmt.Errorf("charly.yml %s.module is not a string", name)
			}
		}
		provided := map[string]map[string]any{}
		if provide, present := node["provide"]; present {
			roles, ok := provide.(map[string]any)
			if !ok {
				return fmt.Errorf("charly.yml %s.provide is not a mapping", name)
			}
			for role, value := range roles {
				byWord, ok := value.(map[string]any)
				if !ok {
					return fmt.Errorf("charly.yml %s.provide.%s is not a mapping", name, role)
				}
				for word, config := range byWord {
					if _, ok := config.(map[string]any); !ok {
						return fmt.Errorf("charly.yml %s.provide.%s.%s is not a mapping", name, role, word)
					}
				}
				provided[role] = byWord
			}
		}
		want.Word = words(provided)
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
	says := served{reply.Module, words(reply.Method)}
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
