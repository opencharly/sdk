package loaderkit

import (
	"io/fs"
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/parser"
	"github.com/opencharly/spec/schema"
)

// TestEveryPlaceholderHasItsShape holds composedShapes to spec's placeholder file, so that a
// placeholder spec adds is no open value here (D-SCH-12).
func TestEveryPlaceholderHasItsShape(t *testing.T) {
	src, err := fs.ReadFile(schema.FS, "placeholder.cue")
	if err != nil {
		t.Fatal(err)
	}
	want, have := definitions(t, string(src)), definitions(t, composedShapes)
	for name := range want {
		if !have[name] {
			t.Errorf("%s has no shape", name)
		}
	}
	for name := range have {
		if !want[name] {
			t.Errorf("%s is no placeholder of spec", name)
		}
	}
}

// TestTheLoaderRefusesWhatAShapeRefuses pins that each composed shape is closed in the loader's schema.
func TestTheLoaderRefusesWhatAShapeRefuses(t *testing.T) {
	for _, tc := range []struct{ def, good, bad string }{
		{"#Need", `gpu: amd: memory: "8G"`, `gpus: amd: {}`},
		{"#Use", `secret: token: src: "/run/token"`, `secret: token: file: "/run/token"`},
		{"#Provide", `endpoint: web: {port: 80, transport: "tcp"}`, `endpoint: web: port: "none"`},
		{"#Step", `{run: "install", command: "true", guard: creates: "/opt/tool"}`, `{run: 42}`},
		{"#DeploymentStep", `{run: "install", command: "true", guard: creates: "/opt/tool"}`, `{run: 42}`},
		{"#BuildManager", `"pixi"`, `"dnf"`},
		{"#PackageManager", `"dnf"`, `"pixi"`},
		{"#DriverWord", `"podman"`, `"dnf"`},
	} {
		def := sharedCueSchema().LookupPath(cue.ParsePath(tc.def))
		if err := def.Unify(cueSchemaCtx().CompileString(tc.good)).Validate(cue.Concrete(true)); err != nil {
			t.Errorf("%s refuses %s: %v", tc.def, tc.good, err)
		}
		if def.Unify(cueSchemaCtx().CompileString(tc.bad)).Validate(cue.Concrete(true)) == nil {
			t.Errorf("%s accepts %s", tc.def, tc.bad)
		}
	}
}

func definitions(t *testing.T, src string) map[string]bool {
	t.Helper()
	file, err := parser.ParseFile("shapes.cue", src)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, d := range file.Decls {
		if f, ok := d.(*ast.Field); ok {
			if name, _, err := ast.LabelName(f.Label); err == nil && strings.HasPrefix(name, "#") {
				out[name] = true
			}
		}
	}
	return out
}
