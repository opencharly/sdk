package plugintest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// cacheCaseTest is the test of the module the cache case runs. It starts the plugin beside it and
// never imports it, as a plugin's own test does.
const cacheCaseTest = `package cachecase_test

import (
	"testing"

	"github.com/opencharly/sdk/plugintest"
)

func TestStartedPlugin(t *testing.T) {
	plugintest.Start(t, "./plugin", nil)
}
`

// TestStartRerunsTheTestWhenThePluginChanges proves the go command sees the plugin's files through
// Start. The plugin's test builds it in a process of its own and never imports it, so the go
// command counts none of its files among the test's inputs and keeps a cached pass when the plugin
// changes. A passing test is run again here after the plugin's code is broken: it must fail,
// because it ran again and the build refused the plugin.
func TestStartRerunsTheTestWhenThePluginChanges(t *testing.T) {
	dir := makeCacheCase(t)
	if out, err := runGoTest(t, dir); err != nil {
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
	out, err := runGoTest(t, dir)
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
		"\nrequire github.com/opencharly/sdk v0.0.0\n\nreplace github.com/opencharly/sdk => " + root + "\n"
	dir := t.TempDir()
	for name, body := range map[string][]byte{
		"go.mod":                           []byte(mod),
		"go.sum":                           read("go.sum"),
		"cachecase_test.go":                []byte(cacheCaseTest),
		filepath.Join("plugin", "main.go"): read("plugintest", "testdata", "probe", "main.go"),
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// runGoTest runs `go test .` in dir, with the module cache only: the case needs no proxy.
func runGoTest(t *testing.T, dir string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "test", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	return string(out), err
}
