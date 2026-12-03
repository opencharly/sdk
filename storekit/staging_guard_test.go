package storekit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// smallTempSites are the only non-test sources in this module allowed to create a temp in
// $TMPDIR (an empty dir argument): each writes a small file. Everything that can be large
// stages in StagingRoot instead.
var smallTempSites = map[string]bool{
	"kit/console.go":        true, // an OCR screenshot
	"kit/grader.go":         true, // a grader prompt
	"packagekit/systemd.go": true, // a few unit files
}

// TestLargeStagingNeverUsesTMPDIR walks every non-test source of the module and fails on an
// os.MkdirTemp/os.CreateTemp whose directory argument is "" outside smallTempSites, so a large
// staging site cannot land in (or move back to) $TMPDIR, a RAM tmpfs on many hosts.
func TestLargeStagingNeverUsesTMPDIR(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s has no go.mod: %v", root, err)
	}
	scanned := 0
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") && path != root {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		f, perr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if perr != nil {
			return perr
		}
		scanned++
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "MkdirTemp" && sel.Sel.Name != "CreateTemp") {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "os" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Value == `""` && !smallTempSites[filepath.ToSlash(rel)] {
				t.Errorf("%s: os.%s(\"\", …) stages in $TMPDIR; stage in storekit.StagingRoot()", rel, sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 100 {
		t.Fatalf("scanned only %d source files from %s — the walk is not reaching the module", scanned, root)
	}
}
