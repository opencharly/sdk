package plugintest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// cacheCaseTest is the test of the module the cache case runs. It starts the plugin beside it and
// never imports it, as a plugin's own test does; once as the package it is, once as the file it is
// named by.
const cacheCaseTest = `package cachecase_test

import (
	"testing"

	"github.com/opencharly/sdk/plugintest"
)

func TestStartedPlugin(t *testing.T) {
	plugintest.Start(t, "./plugin", nil)
}

func TestStartedPluginFromAFile(t *testing.T) {
	plugintest.Start(t, "./plugin/main.go", nil)
}
`

// TestStartRerunsTheTestWhenThePluginChanges proves the go command sees the plugin's files through
// Start when the test names the plugin's package. The plugin's test builds it in a process of its
// own and never imports it, so the go command counts none of its files among the test's inputs and
// keeps a cached pass when the plugin changes.
func TestStartRerunsTheTestWhenThePluginChanges(t *testing.T) {
	rerunAfterBreak(t, makeCacheCase(t), "TestStartedPlugin")
}

// TestStartRerunsTheTestWhenThePluginIsAFile does the same when the test names the plugin's file: the
// package go list lists for it is command-line-arguments, of no module, and its files are the
// plugin's.
func TestStartRerunsTheTestWhenThePluginIsAFile(t *testing.T) {
	rerunAfterBreak(t, makeCacheCase(t), "TestStartedPluginFromAFile")
}

// TestStartRerunsTheTestWhenTheModulesGoModChanges proves Start records the go.mod of the plugin's
// module: its requirements decide the build too, so the go command must run the test again when it
// changes.
func TestStartRerunsTheTestWhenTheModulesGoModChanges(t *testing.T) {
	dir := makeCacheCase(t)
	if out, err := runGoTest(t, dir, "TestStartedPlugin"); err != nil {
		t.Fatalf("the plugin as it stands: %v\n%s", err, out)
	}
	mod := filepath.Join(dir, "go.mod")
	src, err := os.ReadFile(mod)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mod, append(src, []byte("\n// changed\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runGoTest(t, dir, "TestStartedPlugin")
	if err != nil {
		t.Fatalf("the plugin with its go.mod changed: %v\n%s", err, out)
	}
	if strings.Contains(out, "(cached)") {
		t.Fatalf("the go command reused its cached pass after the plugin's go.mod changed:\n%s", out)
	}
}

// TestStartRecordsOnlyThePluginsModule proves the module filter: a file of another module the plugin
// is built from is not recorded, so changing it alone leaves the go command its cached pass. A
// dependency changes for a build through the plugin's go.mod, which Start records.
func TestStartRecordsOnlyThePluginsModule(t *testing.T) {
	dir := makeCacheCase(t)
	if out, err := runGoTest(t, dir, "TestStartedPlugin"); err != nil {
		t.Fatalf("the plugin as it stands: %v\n%s", err, out)
	}
	dep := filepath.Join(dir, "dep", "dep.go")
	src, err := os.ReadFile(dep)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dep, append(src, []byte("\n// changed\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runGoTest(t, dir, "TestStartedPlugin")
	if err != nil {
		t.Fatalf("the plugin with a changed dependency: %v\n%s", err, out)
	}
	if !strings.Contains(out, "(cached)") {
		t.Fatalf("the go command ran the test again after a file of another module changed: only the plugin's own module is recorded\n%s", out)
	}
}

// rerunAfterBreak runs the named test over the module of dir once, breaks the plugin's code, and
// requires the second run to run again and fail on the build: a cached pass after the change is the
// defect.
func rerunAfterBreak(t *testing.T, dir, run string) {
	t.Helper()
	if out, err := runGoTest(t, dir, run); err != nil {
		t.Fatalf("the plugin as it stands: %v\n%s", err, out)
	}
	plugin := filepath.Join(dir, "plugin", "main.go")
	src, err := os.ReadFile(plugin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plugin, append(src, []byte("\nthis is not go\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runGoTest(t, dir, run)
	if err == nil {
		t.Fatalf("the test passed after the plugin's code changed: the go command reused its cached pass\n%s", out)
	}
	if !strings.Contains(out, "syntax error") {
		t.Fatalf("the test failed for another reason than the broken plugin:\n%s", out)
	}
}

// makeCacheCase writes a module whose test starts a plugin beside it and returns its directory.
// The module's requirements are the sdk's own, so it builds with the modules this module already
// resolved and needs no proxy.
func makeCacheCase(t *testing.T) string {
	t.Helper()
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller: no path of this test")
	}
	root := filepath.Dir(filepath.Dir(here)) // the sdk module root
	read := func(parts ...string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(append([]string{root}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const sdkModule = "module github.com/opencharly/sdk"
	mod := string(read("go.mod"))
	if !strings.Contains(mod, sdkModule) {
		t.Fatalf("the sdk's go.mod has no %q line", sdkModule)
	}
	mod = strings.Replace(mod, sdkModule, "module example.com/cachecase", 1) +
		"\nrequire github.com/opencharly/sdk v0.0.0\n\nrequire example.com/dep v0.0.0\n\n" +
		"replace github.com/opencharly/sdk => " + root + "\n\nreplace example.com/dep => ./dep\n"
	// The plugin is built from a module of its own, example.com/dep, beside the module of the test.
	plugin := strings.Replace(string(read("plugintest", "testdata", "probe", "main.go")), "import (\n", "import (\n\t_ \"example.com/dep\"\n", 1)
	dir := t.TempDir()
	for name, body := range map[string][]byte{
		"go.mod":                           []byte(mod),
		"go.sum":                           read("go.sum"),
		"cachecase_test.go":                []byte(cacheCaseTest),
		filepath.Join("plugin", "main.go"): []byte(plugin),
		filepath.Join("dep", "go.mod"):     []byte("module example.com/dep\n\ngo 1.27.5\n"),
		filepath.Join("dep", "dep.go"):     []byte("// Package dep is another module the plugin is built from.\npackage dep\n\n// Name is the plugin's module.\nconst Name = \"example.com/probe\"\n"),
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
		// The go command caches a test result only when every file the test opened had its last
		// change at least two seconds ago, and these were just written.
		old := time.Now().Add(-time.Minute)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// runGoTest runs the named test over the module in dir, with the module cache only: the case needs
// no proxy.
func runGoTest(t *testing.T, dir, run string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "test", "-run", "^"+run+"$", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	return string(out), err
}
