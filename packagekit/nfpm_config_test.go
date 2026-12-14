package packagekit

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/goreleaser/nfpm/v2"
)

// fixtureInputs writes a fake binary + a shared-host plugins dir (one
// charly-lib + plugin-<word> symlinks to it) and returns the paths.
func fixtureInputs(t *testing.T) (binary, pluginsDir string) {
	t.Helper()
	dir := t.TempDir()
	binary = filepath.Join(dir, "charly")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho charly\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pluginsDir = filepath.Join(dir, "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginsDir, "charly-lib"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"plugin-doctor", "plugin-clean", "plugin-secrets"} {
		if err := os.Symlink("charly-lib", filepath.Join(pluginsDir, p)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginsDir, p+".providers"), []byte(p+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		writePluginCandy(t, pluginsDir, p, "")
	}
	return binary, pluginsDir
}

func TestBuildInfo(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackaging()
	opts := BuildOptions{
		Binary:     binary,
		PluginsDir: pluginsDir,
		Version:    "2026.225.1200",
		Arch:       "amd64",
		Variant:    "minimal",
	}

	info, release, err := BuildInfo(pkg, "deb", opts)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo: %v", err)
	}
	if info.Name != "charly-minimal" {
		t.Errorf("Name = %q, want charly-minimal", info.Name)
	}
	if info.Arch != "amd64" {
		t.Errorf("Arch = %q, want amd64", info.Arch)
	}
	if info.Version != "2026.225.1200" {
		t.Errorf("Version = %q", info.Version)
	}
	if len(info.Contents) != 4 { // binary + charly-lib host + 1 plugin symlink + 1 .providers
		t.Errorf("Contents = %d entries, want 4", len(info.Contents))
	}
	if info.Contents[0].Destination != "/usr/bin/charly" {
		t.Errorf("binary destination = %q", info.Contents[0].Destination)
	}

	// archlinux: arch mapped + optdepends carried on the format (injected post-build).
	info, release, err = BuildInfo(pkg, "archlinux", opts)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo archlinux: %v", err)
	}
	if info.ArchLinux.Arch != "x86_64" {
		t.Errorf("ArchLinux.Arch = %q, want x86_64", info.ArchLinux.Arch)
	}
}

// A release built before 10:00 UTC carries a leading zero, which every package keeps.
func TestBuildInfoKeepsTheCalVerAsWritten(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	for _, format := range []string{"deb", "rpm", "archlinux"} {
		info, release, err := BuildInfo(testPackaging(), format, BuildOptions{
			Binary: binary, PluginsDir: pluginsDir, Version: "2026.347.0634", Arch: "amd64", Variant: "minimal",
		})
		t.Cleanup(release)
		if err != nil {
			t.Fatalf("BuildInfo %s: %v", format, err)
		}
		if got := nfpm.WithDefaults(info).Version; got != "2026.347.0634" {
			t.Errorf("%s: packaged version = %q, want 2026.347.0634", format, got)
		}
	}
}

func TestBuildInfoMissingPlugin(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackaging()
	opts := BuildOptions{
		Binary:     binary,
		PluginsDir: pluginsDir,
		Version:    "2026.225.1200",
		Arch:       "amd64",
		Variant:    "broken", // lists plugin-nope, absent from the fixture plugins dir
	}
	if _, _, err := BuildInfo(pkg, "deb", opts); err == nil {
		t.Fatal("expected error for variant plugin missing from the plugins dir")
	}
}

func TestBuildInfoVariantRelationships(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackaging()
	// The shared fixture carries a deliberate "broken" variant (a plugin absent
	// from the plugins dir) exercised by TestBuildInfoMissingPlugin; drop it so
	// every family member here actually builds.
	delete(pkg.Variant, "broken")

	// The variant family is mutually-exclusive over a shared file set, so each
	// package must Provides the base name and Conflicts every OTHER family member —
	// otherwise `pacman -S charly-minimal` over `charly` aborts on the shared
	// /usr/bin/charly + plugin paths (the defect this covers). It must NOT declare
	// Replaces: the replacer of an INSTALLED member has to be unique, or a routine
	// `pacman -Syu` finds two candidates and dies inside the transaction
	// (opencharly/charly-arch#13), and a flavour is meant to keep its flavour
	// across upgrades. The family is format-derived, so assert it directly.
	for _, format := range []string{"archlinux", "deb", "rpm"} {
		family := pkg.PackageNames()
		for _, variant := range VariantNames(pkg) {
			info, release, err := BuildInfo(pkg, format, BuildOptions{
				Binary: binary, PluginsDir: pluginsDir, Version: "2026.225.1200",
				Arch: "amd64", Variant: variant,
			})
			t.Cleanup(release)
			if err != nil {
				t.Fatalf("BuildInfo(%s, %q): %v", format, variant, err)
			}
			if !reflect.DeepEqual(info.Provides, []string{"charly"}) {
				t.Errorf("%s/%s Provides = %v, want [charly]", format, variant, info.Provides)
			}
			var want []string
			for _, fam := range family {
				if fam != info.Name {
					want = append(want, fam)
				}
			}
			if !reflect.DeepEqual(info.Conflicts, want) {
				t.Errorf("%s/%s Conflicts = %v, want %v", format, variant, info.Conflicts, want)
			}
			if len(info.Replaces) != 0 {
				t.Errorf("%s/%s Replaces = %v, want none: a mutual replace makes `pacman -Syu` unresolvable for the installed member", format, variant, info.Replaces)
			}
			for _, n := range append(append([]string{}, info.Conflicts...), info.Replaces...) {
				if n == info.Name {
					t.Errorf("%s/%s lists ITSELF (%q) in conflicts/replaces", format, variant, n)
				}
			}
		}
	}

	// The family: the variant keyed by the name is plain `charly`.
	info, release, err := BuildInfo(pkg, "deb", BuildOptions{
		Binary: binary, PluginsDir: pluginsDir, Version: "2026.225.1200",
		Arch: "amd64", Variant: "minimal",
	})
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo(deb, minimal): %v", err)
	}
	if info.Name != "charly-minimal" {
		t.Fatalf("Name = %q, want charly-minimal", info.Name)
	}
	want := []string{"charly", "charly-full"}
	if !reflect.DeepEqual(info.Conflicts, want) {
		t.Errorf("deb/minimal Conflicts = %v, want %v", info.Conflicts, want)
	}
}

func TestBuildInfoValidate(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackaging()
	opts := BuildOptions{
		Binary:     binary,
		PluginsDir: pluginsDir,
		Version:    "2026.225.1200",
		Arch:       "amd64",
	}
	info, release, err := BuildInfo(pkg, "deb", opts)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo: %v", err)
	}
	info = nfpm.WithDefaults(info)
	if err := nfpm.Validate(info); err != nil {
		t.Fatalf("nfpm.Validate: %v", err)
	}
}

// A packaging fix to an already-published version is a NEW pkgrel, not a rewritten -1: the
// artifact changed (corrected metadata) while the upstream version did not, and a client that
// already holds -1 would never see a rewritten file under the same name. Empty means the first
// build. (This is how opencharly/layer-charly#23's repaired packages get published.)
func TestBuildInfoAppliesThePackageRelease(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackaging()
	base := BuildOptions{Binary: binary, PluginsDir: pluginsDir, Version: "2026.326.1922", Arch: "amd64", Formats: []string{"archlinux"}}

	first, release, err := BuildInfo(pkg, "archlinux", base)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo (no release): %v", err)
	}
	if first.Release != "" {
		t.Errorf("Release = %q, want empty: a caller that does not ask for a republish must keep nFPM's own naming (deb carries no suffix, rpm/archlinux -1)", first.Release)
	}

	base.Release = "2"
	second, release, err := BuildInfo(pkg, "archlinux", base)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo (release 2): %v", err)
	}
	if second.Release != "2" {
		t.Errorf("Release = %q, want \"2\"", second.Release)
	}
	if second.Version != "2026.326.1922" {
		t.Errorf("Version = %q, the upstream version must not move with the release", second.Version)
	}
}
