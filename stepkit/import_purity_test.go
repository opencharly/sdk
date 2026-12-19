package stepkit

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stepkit is the one sdk package the host imports for the step engine, so it names only the
// standard library and the spec contract module: a mechanism package imported here would reach
// core's import graph through it.
func TestImportsOnlyTheStandardLibraryAndSpec(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("list the package's files: files=%d err=%v", len(files), err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			stdlib := !strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
			if stdlib || strings.HasPrefix(path, "github.com/opencharly/spec/") {
				continue
			}
			t.Errorf("%s imports %q: stepkit may import only the standard library and github.com/opencharly/spec/...", name, path)
		}
	}
}
