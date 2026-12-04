package deploykit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/sdk/charlylib/hostgen"
	"github.com/opencharly/spec/spec"
)

// writePackagingProject lays out a packaging project the way opencharly/charly holds it: a
// charly.yml at its root, the packaging candy in packaging/, and the welded pins in
// scripts/host-command-plugins.txt.
func writePackagingProject(t *testing.T, pins string) string {
	t.Helper()
	project := t.TempDir()
	for path, body := range map[string]string{
		"charly.yml":           "repo: github.com/opencharly/charly\n",
		"packaging/charly.yml": "charly-packaging:\n    candy:\n        description: packaging\n",
		weldedPinsFile:         pins,
	} {
		full := filepath.Join(project, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return project
}

// fakeDevPluginsBuild replaces the clone, the Go build and the providers manifest with fakes:
// a clone writes the plugin's candy (its go.mod naming an sdk version, and its charly.yml), the
// host build writes the binary it is asked for. It returns the commands run.
func fakeDevPluginsBuild(t *testing.T) *[][]string {
	t.Helper()
	origCmd, origProv, origRoot := devPluginsCommand, devPluginsProviders, devPluginsRoot
	t.Cleanup(func() { devPluginsCommand, devPluginsProviders, devPluginsRoot = origCmd, origProv, origRoot })
	store := t.TempDir()
	devPluginsRoot = func() (string, error) { return store, nil }
	var ran [][]string
	devPluginsCommand = func(_ context.Context, _ string, _ []string, name string, args ...string) error {
		ran = append(ran, append([]string{name}, args...))
		switch {
		case name == "git" && args[0] == "init":
			dest := args[len(args)-1]
			plugin := filepath.Base(dest)
			candy := filepath.Join(dest, "candy", plugin)
			if err := os.MkdirAll(candy, 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(candy, "go.mod"), []byte("module x\n\nrequire github.com/opencharly/sdk v0.2026260.1434\n"), 0o644); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(candy, "charly.yml"), []byte(plugin+":\n    candy: {}\n"), 0o644)
		case name == "go" && args[0] == "build":
			return os.WriteFile(args[slices.Index(args, "-o")+1], []byte("shared host"), 0o755)
		}
		return nil
	}
	devPluginsProviders = func(_ context.Context, _, candyDir string) ([]byte, error) {
		return []byte("command:" + strings.TrimPrefix(filepath.Base(candyDir), "plugin-") + "\n"), nil
	}
	return &ran
}

// A check bed's dev package ships the welded plugins of the build under test (D-CHK-4): with no
// plugins directory given, generateLocalPkg builds the shared-host layout from the packaging
// project's own pins and hands it to generate-packages — never the baked /usr/lib/charly/plugins
// of whatever charly the host has installed, which a host may not have at all.
func TestGenerateLocalPkg_BuildsTheWeldedPluginsWhenNoneIsGiven(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	project := writePackagingProject(t, "plugin-clean@v2026.261.0029\nplugin-vm@v2026.261.0009\n")
	ran := fakeDevPluginsBuild(t)
	s := &LocalPkgInstallStep{CandyName: "charly", CandyDir: filepath.Join(project, "packaging"), Format: "pac", LocalPkg: testPacLocalPkgDef()}

	files, err := generateLocalPkg(context.Background(), s, &spec.LocalPkgBuildContext{Binary: fakeCharly}, false)
	if err != nil {
		t.Fatalf("generateLocalPkg: %v", err)
	}
	arg, err := os.ReadFile(filepath.Join(filepath.Dir(files[0]), "plugins-arg"))
	if err != nil {
		t.Fatal(err)
	}
	dir := string(arg)
	if !hasSharedHost(dir) {
		t.Fatalf("generate-packages got --plugins %q, which holds no %s", dir, sharedHostBinary)
	}
	for _, p := range []string{"plugin-clean", "plugin-vm"} {
		if target, err := os.Readlink(filepath.Join(dir, p)); err != nil || target != sharedHostBinary {
			t.Errorf("%s -> %q (%v), want a symlink to %s", p, target, err, sharedHostBinary)
		}
		for _, f := range []string{p + ".providers", p + ".candy.yml"} {
			if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
				t.Errorf("%s: %v", f, err)
			}
		}
	}
	if err := CleanupBuiltPackageFiles(files); err != nil {
		t.Fatal(err)
	}

	// The directory is kept per pin set: a second package of the same pins builds nothing.
	builds := len(*ran)
	again, err := generateLocalPkg(context.Background(), s, &spec.LocalPkgBuildContext{Binary: fakeCharly}, false)
	if err != nil {
		t.Fatalf("second generateLocalPkg: %v", err)
	}
	if err := CleanupBuiltPackageFiles(again); err != nil {
		t.Fatal(err)
	}
	if len(*ran) != builds {
		t.Errorf("the second package ran %v, want no rebuild of the same pins", (*ran)[builds:])
	}
}

// The shared host links the highest sdk version the pinned plugins require, as Go's minimal
// version selection picks it, and the generated go.mod requires exactly that.
func TestPinnedSDKVersionIsTheHighestRequired(t *testing.T) {
	src := t.TempDir()
	for name, v := range map[string]string{"plugin-a": "v0.2026234.347", "plugin-b": "v0.2026266.1111", "plugin-c": "v0.2026260.1434"} {
		dir := filepath.Join(src, name, "candy", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\nrequire (\n\tgithub.com/opencharly/sdk "+v+"\n)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := pinnedSDKVersion(src, []hostgen.Pin{{Name: "plugin-a"}, {Name: "plugin-b"}, {Name: "plugin-c"}})
	if err != nil || got != "v0.2026266.1111" {
		t.Errorf("pinnedSDKVersion = %q, %v; want v0.2026266.1111", got, err)
	}
}

// TestGenerateLocalPkg_BuildsTheStepsVariant proves a check instance builds the variant that
// names the installed package (D-CHK-4, D-CANDY-6): the step's variant reaches the package build.
func TestGenerateLocalPkg_BuildsTheStepsVariant(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	s := &LocalPkgInstallStep{PackageName: "charly-full", Variant: "full", CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: testPacLocalPkgDef()}
	files, err := generateLocalPkg(context.Background(), s, &spec.LocalPkgBuildContext{Binary: fakeCharly, PluginsDir: t.TempDir()}, false)
	if err != nil {
		t.Fatalf("generateLocalPkg: %v", err)
	}
	t.Cleanup(func() {
		if err := CleanupBuiltPackageFiles(files); err != nil {
			t.Error(err)
		}
	})
	got, err := os.ReadFile(filepath.Join(filepath.Dir(files[0]), "variant-arg"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "full" {
		t.Errorf("generate-packages got --variant %q, want full", got)
	}
}

// TestFetchPluginAtTag_Live fetches a pinned plugin from GitHub — the live boundary of a check
// instance's plugins build — and reads the sdk version its module requires. It skips visibly
// when GitHub cannot be reached; it never fakes the fetch.
func TestFetchPluginAtTag_Live(t *testing.T) {
	p := hostgen.Pin{Name: "plugin-clean", Tag: "v2026.261.0029"}
	ctx := context.Background()
	if err := exec.CommandContext(ctx, "git", "ls-remote", "--exit-code", "https://github.com/opencharly/"+p.Name+".git", "refs/tags/"+p.Tag).Run(); err != nil {
		t.Skipf("GitHub unreachable or %s@%s not published: %v", p.Name, p.Tag, err)
	}
	src := t.TempDir()
	if err := fetchPluginAtTag(ctx, src, filepath.Join(src, p.Name), p); err != nil {
		t.Fatalf("fetchPluginAtTag: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pluginCandyDir(src, p), "go.mod")); err != nil {
		t.Fatalf("the fetched plugin has no candy module: %v", err)
	}
	v, err := pinnedSDKVersion(src, []hostgen.Pin{p})
	if err != nil || !strings.HasPrefix(v, "v0.") {
		t.Errorf("pinnedSDKVersion = %q, %v; want the sdk version %s requires", v, err, p.Name)
	}
}
