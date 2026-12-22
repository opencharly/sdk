package loaderkit

import (
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/parser"
	"github.com/opencharly/spec/schema"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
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

// TestAGateHoldsWhatASchemaCites pins the shapes in the second composition, the one a plugin's own
// schema is judged in.
func TestAGateHoldsWhatASchemaCites(t *testing.T) {
	gates := map[string]spec.KindGate{"probe": {Def: "#Probe", Source: `package schema

import "github.com/opencharly/spec/schema"

#Probe: {need?: schema.#Need, step?: [...schema.#Step], manager?: schema.#BuildManager}
`}}
	validate := func(body string) error {
		return ValidateEntityCUEWithGates("probe", "probe", cueSchemaCtx().CompileString(body), gates)
	}
	if err := validate(`{need: gpu: amd: {}, step: [{run: "install", command: "true", guard: creates: "/opt/tool"}], manager: "pixi"}`); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{`need: gpus: {}`, `need: gpu: amd: memory: 5`, `step: [{run: 42}]`, `manager: "dnf"`} {
		if validate(bad) == nil {
			t.Errorf("a gate accepts %s", bad)
		}
	}
}

// TestADecodeRefusesWhatAShapeRefuses: the Go types of a need, a use and a provide are open maps, so the
// load holds them to their shapes.
func TestADecodeRefusesWhatAShapeRefuses(t *testing.T) {
	decode := func(body string) error {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		var candy spec.CandyYAML
		return DecodeEntityViaCUE(&doc, reflect.TypeFor[spec.CandyYAML](), &candy, "candy \"web\"")
	}
	for _, good := range []string{"need: {gpu: {}}", "need: {gpu: {amd: {memory: 8G}}}", "use: {secret: {token: {src: /run/token}}}", "provide: {endpoint: {web: {port: 80}}}"} {
		if err := decode(good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	for bad, field := range map[string]string{
		"need: {gpu: {amd: {memory: [1]}}}":      "need",
		"need: {gpu: {amd: {exclusive: maybe}}}": "need",
		"need: {gpu: }":                          "need",
		"need: {gpus: {amd: {}}}":                "need",
		"use: {secret: {token: {file: /t}}}":     "use",
		"provide: {endpoint: {web: {port: x}}}":  "provide",
	} {
		if err := decode(bad); err == nil || !strings.HasPrefix(err.Error(), `candy "web": `+field+": ") {
			t.Errorf("%s: %v", bad, err)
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
