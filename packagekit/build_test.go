package packagekit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goreleaser/nfpm/v2"
)

// TestBuild exercises the full nFPM build for every registered format from a
// fixture packaging section + binary + plugins dir, and asserts the written
// package structure (contents + deps + optdepends + variant plugin sets).
func TestBuild(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackaging()
	out := t.TempDir()
	opts := BuildOptions{
		Binary:     binary,
		PluginsDir: pluginsDir,
		Version:    "2026.225.1200",
		Arch:       "amd64",
		Variant:    "minimal",
		Formats:    []string{"deb", "rpm", "archlinux"},
		Out:        out,
	}
	written, err := Build(pkg, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(written) != 3 {
		t.Fatalf("written = %d packages, want 3", len(written))
	}
	for _, path := range written {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("written package %s: %v", path, err)
		}
	}
	// The archlinux package must carry the injected optdepends.
	var archPkg string
	for _, path := range written {
		if strings.HasSuffix(path, ".pkg.tar.zst") {
			archPkg = path
		}
	}
	if archPkg == "" {
		t.Fatal("no archlinux package written")
	}
	got := readPkgInfo(t, archPkg)
	if !strings.Contains(got, "optdepend = qemu-full: full-system VM support") {
		t.Errorf("archlinux package missing injected optdepends:\n%s", got)
	}
	// The variant relationships, asserted at the ARTIFACT boundary: the written
	// package's own .PKGINFO must refuse co-install with its siblings and must NOT
	// declare a replace. A mutual replace makes a routine `pacman -Syu` unresolvable
	// for the installed member — pacman finds two sibling replacers and the
	// transaction dies (opencharly/charly-arch#13):
	//     error: unresolvable package conflicts detected
	//     :: charly-full-<ver> and charly-minimal-<ver> are in conflict
	if !strings.Contains(got, "provides = charly") {
		t.Errorf("archlinux package must Provides the base name:\n%s", got)
	}
	for _, sibling := range []string{"charly", "charly-full"} {
		if !strings.Contains(got, "conflict = "+sibling) {
			t.Errorf("archlinux package must Conflict %s:\n%s", sibling, got)
		}
	}
	if strings.Contains(got, "\nreplaces = ") {
		t.Errorf("archlinux package must NOT declare replaces (a mutual replace makes `-Syu` unresolvable):\n%s", got)
	}
}

// TestBuildNameVariant builds the variant keyed by the packaging name (plain `charly`).
func TestBuildNameVariant(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackaging()
	out := t.TempDir()
	opts := BuildOptions{
		Binary:     binary,
		PluginsDir: pluginsDir,
		Version:    "2026.225.1200",
		Arch:       "amd64",
		Formats:    []string{"deb"},
		Out:        out,
	}
	written, err := Build(pkg, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(written) != 1 {
		t.Fatalf("written = %d, want 1", len(written))
	}
	if !strings.Contains(filepath.Base(written[0]), "charly_2026.225.1200") {
		t.Errorf("name-variant package name = %s, want charly_2026.225.1200", filepath.Base(written[0]))
	}
}

// TestBuildOneAppliesPassphrases proves the buildOne wiring: the env-var
// passphrase must reach the nfpm.Info that buildOne constructs (via buildInfo).
// It fails if the applyPassphrases call is removed from the build path —
// TestApplyPassphrases alone would not catch that, since it exercises the
// helper in isolation.
func TestBuildOneAppliesPassphrases(t *testing.T) {
	t.Setenv("NFPM_PASSPHRASE", "general")
	t.Setenv("NFPM_RPM_PASSPHRASE", "rpm-only")
	binary, pluginsDir := fixtureInputs(t)
	opts := BuildOptions{
		Binary:     binary,
		PluginsDir: pluginsDir,
		Version:    "2026.225.1200",
		Arch:       "amd64",
		Variant:    "minimal",
		Out:        t.TempDir(),
	}
	deb, release, err := buildInfo(testPackaging(), "deb", opts)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("buildInfo(deb): %v", err)
	}
	if deb.Deb.Signature.KeyPassphrase != "general" {
		t.Errorf("deb passphrase = %q, want general (from the buildOne wiring)", deb.Deb.Signature.KeyPassphrase)
	}
	rpm, release, err := buildInfo(testPackaging(), "rpm", opts)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("buildInfo(rpm): %v", err)
	}
	if rpm.RPM.Signature.KeyPassphrase != "rpm-only" {
		t.Errorf("rpm passphrase = %q, want rpm-only (per-format override)", rpm.RPM.Signature.KeyPassphrase)
	}
}

// TestApplyPassphrases verifies the NFPM_*_PASSPHRASE env vars reach the
// nfpm.Info signing fields (the struct-direct path skips nFPM's Parse-time
// env expansion). Precedence: the general NFPM_PASSPHRASE fills deb/rpm,
// and the per-format override wins.
func TestApplyPassphrases(t *testing.T) {
	t.Setenv("NFPM_PASSPHRASE", "general")
	t.Setenv("NFPM_RPM_PASSPHRASE", "rpm-only")
	t.Setenv("NFPM_MSIX_PASSPHRASE", "msix-only")
	info := &nfpm.Info{}
	applyPassphrases(info)
	if info.Deb.Signature.KeyPassphrase != "general" {
		t.Errorf("deb passphrase = %q, want general", info.Deb.Signature.KeyPassphrase)
	}
	if info.RPM.Signature.KeyPassphrase != "rpm-only" {
		t.Errorf("rpm passphrase = %q, want rpm-only (per-format override)", info.RPM.Signature.KeyPassphrase)
	}
	if info.MSIX.Signature.KeyPassphrase != "msix-only" {
		t.Errorf("msix passphrase = %q, want msix-only", info.MSIX.Signature.KeyPassphrase)
	}
}

// TestBuildRefusesRetiredFormats — charly no longer builds Alpine (apk) or
// OpenWrt (ipk) packages (opencharly/opencharly#1419): their nFPM packagers are
// not registered, so a request for either fails loudly instead of writing a
// package, and the default format set (every registered packager) excludes them.
func TestBuildRefusesRetiredFormats(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	for _, format := range []string{"apk", "ipk"} {
		_, err := Build(testPackaging(), BuildOptions{
			Binary: binary, PluginsDir: pluginsDir, Version: "2026.225.1200",
			Arch: "amd64", Variant: "minimal", Formats: []string{format}, Out: t.TempDir(),
		})
		if err == nil {
			t.Errorf("Build(%s) succeeded; want an error (the %s packager is retired)", format, format)
		}
	}
	for _, f := range nfpm.Enumerate() {
		if f == "apk" || f == "ipk" {
			t.Errorf("nfpm.Enumerate() still registers %q", f)
		}
	}
}
