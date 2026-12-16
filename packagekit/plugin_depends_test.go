package packagekit

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// writePluginCandy writes <pluginsDir>/<plugin>.candy.yml — the candy the release ships
// beside each plugin binary. body is the candy body's package declarations (indented
// under `candy:`), or "" for a candy that declares no packages.
func writePluginCandy(t *testing.T, pluginsDir, plugin, body string) {
	t.Helper()
	doc := "version: 2026.336.1200\n" + plugin + ":\n    candy:\n        description: fixture plugin\n" + body
	if err := os.WriteFile(filepath.Join(pluginsDir, plugin+pluginCandySuffix), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
}

// secretsLike declares top, format-level and OS-level packages (bare-name shorthand,
// as authored).
const secretsLike = `        package:
            - gnupg
        os_override:
            deb:
                package: [libsecret-tools]
            ubuntu:
                package: [pinentry-curses]
            arch:
                package: [pinentry]
`

// gitLike declares one top package that overlaps nothing but core's own list.
const gitLike = `        package:
            - git
            - openssh-client
`

func pluginDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writePluginCandy(t, dir, "plugin-a", secretsLike)
	writePluginCandy(t, dir, "plugin-b", gitLike)
	writePluginCandy(t, dir, "plugin-c", "") // declares nothing
	return dir
}

func TestPluginDependsResolvesTheCascadePerFormatAndOS(t *testing.T) {
	dir := pluginDir(t)
	cases := []struct {
		format, os string
		want       []string
	}{
		// top, then the format-level section, then the OS section; plugins in list order.
		{"deb", "ubuntu", []string{"gnupg", "libsecret-tools", "pinentry-curses", "git", "openssh-client"}},
		{"archlinux", "arch", []string{"gnupg", "pinentry", "git", "openssh-client"}},
		// an OS with no section of its own still gets the top + format-level packages.
		{"deb", "debian", []string{"gnupg", "libsecret-tools", "git", "openssh-client"}},
		{"rpm", "fedora", []string{"gnupg", "git", "openssh-client"}},
	}
	for _, c := range cases {
		got, err := PluginDepends(dir, []string{"a", "b", "c"}, c.format, c.os)
		if err != nil {
			t.Fatalf("%s/%s: %v", c.format, c.os, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s/%s = %v, want %v", c.format, c.os, got, c.want)
		}
	}
}

func TestPluginDependsWithoutOSFailsOnOSLevelSections(t *testing.T) {
	dir := pluginDir(t)
	_, err := PluginDepends(dir, []string{"a"}, "deb", "")
	if err == nil {
		t.Fatal("expected an error: plugin-a declares OS-level packages and no OS was given")
	}
	for _, want := range []string{"plugin-a", "[arch ubuntu]", "--os"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	// A plugin with only OS-agnostic declarations needs no OS.
	got, err := PluginDepends(dir, []string{"b", "c"}, "deb", "")
	if err != nil {
		t.Fatalf("OS-agnostic plugins: %v", err)
	}
	if want := []string{"git", "openssh-client"}; !reflect.DeepEqual(got, want) {
		t.Errorf("OS-agnostic = %v, want %v", got, want)
	}
}

func TestPluginDependsFormatsWithoutPackagesContributeNothing(t *testing.T) {
	dir := pluginDir(t)
	for _, format := range []string{"msix"} {
		got, err := PluginDepends(dir, []string{"a"}, format, "")
		if err != nil || got != nil {
			t.Errorf("%s = %v, %v; want nil, nil", format, got, err)
		}
	}
}

func TestPluginDependsMissingCandyFailsLoudlyOnEveryFormat(t *testing.T) {
	dir := pluginDir(t)
	for _, format := range []string{"deb", "msix"} {
		_, err := PluginDepends(dir, []string{"nope"}, format, "ubuntu")
		if err == nil || !strings.Contains(err.Error(), "plugin-nope ships no candy") {
			t.Errorf("%s: err = %v, want a 'plugin-nope ships no candy' error", format, err)
		}
	}
}

func TestPluginDependsRefusesWhatItCannotExpress(t *testing.T) {
	dir := t.TempDir()
	// A section carrying a package repository: a Depends cannot add a repo.
	writePluginCandy(t, dir, "plugin-repo", `        os_override:
            ubuntu:
                package: [tailscale]
                package_repo:
                    tailscale:
                        url: https://pkgs.tailscale.com/stable/ubuntu
`)
	_, err := PluginDepends(dir, []string{"repo"}, "deb", "ubuntu")
	if err == nil || !strings.Contains(err.Error(), "[repo]") {
		t.Errorf("err = %v, want it to name the [repo] a Depends cannot express", err)
	}
}

// TestPluginDependsCountsOnlyThePluginsOwnDeclarations pins the D-CANDY-6 contract:
// a plugin candy's own package: is the statement of what it needs to run; the
// candies it composes (require:) are image composition and stay out of the union.
func TestPluginDependsCountsOnlyThePluginsOwnDeclarations(t *testing.T) {
	dir := t.TempDir()
	writePluginCandy(t, dir, "plugin-require", `        package: [gh]
        require:
            - '@github.com/opencharly/layer-gh:v2026.272.0136'
`)
	got, err := PluginDepends(dir, []string{"require"}, "deb", "ubuntu")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"gh"}; !reflect.DeepEqual(got, want) {
		t.Errorf("= %v, want %v", got, want)
	}
}

func TestBuildInfoDependsUnionsThePluginPackages(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	// plugin-clean is in the "charly" variant of testPackaging; give it packages, one
	// of which (openssh-client) the deb format also lists, to prove the dedup.
	writePluginCandy(t, pluginsDir, "plugin-clean", `        package:
            - gnupg
            - openssh-client
`)
	pkg := testPackaging()
	pkg.Depend = map[string][]string{"deb": {"podman", "openssh-client"}} // core's own; openssh-client overlaps the plugin
	opts := BuildOptions{Binary: binary, PluginsDir: pluginsDir, Version: "2026.225.1200", Arch: "amd64", OS: "ubuntu"}
	name, v, err := ResolveVariant(pkg, "deb", "")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(v.Plugin, "clean") {
		t.Fatalf("fixture drift: the variant %s does not list clean: %v", name, v.Plugin)
	}
	info, release, err := BuildInfo(pkg, "deb", opts)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo: %v", err)
	}
	want := []string{"podman", "openssh-client", "gnupg"}
	if !reflect.DeepEqual(info.Depends, want) {
		t.Errorf("Depends = %v, want %v (format depends ∪ plugin packages, deduped)", info.Depends, want)
	}
	if !contains(info.Depends, "gnupg") {
		t.Errorf("Depends %v lacks the plugin-declared gnupg", info.Depends)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestBuildInfoVariantDependPluginsAreUnionedNotShipped pins the variant's `depend`
// (D-CANDY-6): a plugin named there contributes its packages to Depends but is not
// shipped, and core's `depend` is read under the charly format key (archlinux → pac).
func TestBuildInfoVariantDependPluginsAreUnionedNotShipped(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	writePluginCandy(t, pluginsDir, "plugin-compiled", `        package:
            - jq
`)
	pkg := testPackaging()
	pkg.Depend = map[string][]string{"pac": {"podman"}, "deb": {"not-for-arch"}}
	pkg.Variant["cloud"] = &spec.PackagingVariant{Plugin: []string{"doctor"}, Depend: []string{"compiled"}}
	info, release, err := BuildInfo(pkg, "archlinux", BuildOptions{
		Binary: binary, PluginsDir: pluginsDir, Version: "2026.225.1200", Arch: "amd64", Variant: "cloud", OS: "arch",
	})
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo: %v", err)
	}
	if info.Name != "charly-cloud" {
		t.Errorf("Name = %q, want charly-cloud", info.Name)
	}
	if want := []string{"podman", "jq"}; !reflect.DeepEqual(info.Depends, want) {
		t.Errorf("Depends = %v, want %v (depend.pac ∪ the depend plugin's packages)", info.Depends, want)
	}
	for _, c := range info.Contents {
		if strings.Contains(c.Destination, "plugin-compiled") {
			t.Errorf("the depend-only plugin was shipped: %s", c.Destination)
		}
	}
}

// TestPluginDependsTreatsAnApkSectionAsOSLevel — an `apk:` os_override section is an
// OS-level section, so with no target OS the call fails by name instead of dropping
// its packages.
func TestPluginDependsTreatsAnApkSectionAsOSLevel(t *testing.T) {
	dir := t.TempDir()
	writePluginCandy(t, dir, "plugin-apk", `        package:
            - git
        os_override:
            apk:
                package: [openssh-client-default]
`)
	_, err := PluginDepends(dir, []string{"apk"}, "deb", "")
	if err == nil {
		t.Fatal("PluginDepends(deb, no OS) = nil; an apk: section is OS-level and must be named")
	}
	if !strings.Contains(err.Error(), "apk") {
		t.Errorf("the error should name the OS-level section; got: %v", err)
	}
}

// A candy's candy-level content (a top-level manager package) is the image-independent
// base section. With no OS given it must not be mistaken for an OS level:
// PluginDepends succeeds, and it fails if the base-section exclusion in osLevelSections is
// removed (the base would then be listed as an OS level and refused).
func TestPluginDependsBaseSectionNeedsNoOS(t *testing.T) {
	dir := pluginDir(t)
	writePluginCandy(t, dir, "plugin-d", `        package:
            - git
            - name: npm:top
`)
	got, err := PluginDepends(dir, []string{"d"}, "deb", "")
	if err != nil {
		t.Fatalf("a candy-level base section must need no OS: %v", err)
	}
	if want := []string{"git"}; !reflect.DeepEqual(got, want) {
		t.Errorf("base-only candy = %v, want %v", got, want)
	}
}

// A candy-level `package_repo:` cannot be expressed as a package Depends: with no OS given,
// PluginDepends refuses it as an unexpressible extra rather than dropping it silently.
func TestPluginDependsBaseRepoRefusedWithoutOS(t *testing.T) {
	dir := pluginDir(t)
	writePluginCandy(t, dir, "plugin-e", `        package:
            - git
        package_repo:
            tools: {url: https://tools.invalid/repo}
`)
	_, err := PluginDepends(dir, []string{"e"}, "deb", "")
	if err == nil || !strings.Contains(err.Error(), "repo") {
		t.Fatalf("PluginDepends = %v, want the unexpressible repo refused", err)
	}
}
