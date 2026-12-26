package deploykit

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/spec"
)

// Tests for the localpkg subsystem relocated from charly core (W3): the two
// package build (generateLocalPkg), the shared
// transfer+install leg (TransferAndInstallPkgs), the venue gate
// (VenueHasPkgManager), the deploy-time executor (ExecLocalPkgInstall), the
// image-build render (RenderLocalPkgImageInstall), and the dep-builder
// (BuildDepPkgsOnHost). Every test here is PURE — no *Config, no live *Candy
// graph, no provider registry — matching the source file's own design
// (sdk/deploykit/localpkg.go). The old SOURCE-BUILD machinery tests
// (ResolveLocalPkgDir / BuildLocalPkgOnHost / stageLocalPkgSource) are GONE
// with the machinery they proved — the nFPM cutover replaced source builds
// with the two package-FILE legs below.

// testPacLocalPkgDef returns a LocalPkgDef mirroring charly.yml's `pac.local_pkg`
// block — the config that drives the localpkg mechanism. Tests use it so they
// exercise the SAME config-driven path the loader produces, without parsing YAML.
// PkgGlob/SourceSentinel/BuildTemplate/DepBuilder are GONE from the schema (the
// release-package plugin builds packages now); the package-file glob is DERIVED
// from the download_template URL (localPkgGlobFromDownload).
func testPacLocalPkgDef() *LocalPkgDef {
	return &LocalPkgDef{
		DownloadTemplate: "https://opencharly.github.io/charly-arch/${ARCH}/charly-${ARCH}.pkg.tar.zst",
		InstallTemplate:  "pacman -U --noconfirm {{.StageDir}}/{{.Glob}}",
		Probe:            "command -v pacman",
	}
}

// writeFakeCharly writes a fake `charly` binary into a temp dir and returns its
// path. `version` prints a CalVer; `release-package` writes a package file
// matching the derived glob into --out, unless --arch is "none" (writes
// nothing) or "fail" (exits 1). Tests pass the path as LocalPkgBuildContext.Binary.
func writeFakeCharly(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
# fake charly binary for tests.
if [ "$1" = "version" ]; then
  echo "2026.225.1200"
  exit 0
fi
if [ "$1" = "release-package" ]; then
  out=""
  arch=""
  prev=""
  for arg in "$@"; do
    if [ "$prev" = "--out" ]; then out="$arg"; fi
    if [ "$prev" = "--arch" ]; then arch="$arg"; fi
    if [ "$arg" = "--plugins" ]; then echo "charly: error: unexpected argument --plugins" >&2; exit 80; fi
    if [ "$prev" = "--variant" ]; then variant="$arg"; fi
    prev="$arg"
  done
  if [ -z "$out" ]; then
    echo "fake charly: release-package missing --out" >&2
    exit 2
  fi
  case "$arch" in
    none) ;; # write nothing — the caller must error on an empty glob match
    fail) echo "fake charly: release-package failed" >&2; exit 1 ;;
    *) printf 'package-content\n' > "$out/charly-2026.225.1200-1-x86_64.pkg.tar.zst"; printf '%s' "$variant" > "$out/variant-arg" ;;
  esac
  exit 0
fi
echo "fake charly: unknown command: $*" >&2
exit 1
`
	path := filepath.Join(dir, "charly")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// localPkgRecExec records RunSystem scripts + PutFile dests so the install-body
// tests can assert the transfer+install leg without a real venue.
type localPkgRecExec struct {
	systemScripts []string
	userScripts   []string
	putDests      []string
	probeYes      bool // canned answer for the config-driven package-manager probe
}

func (e *localPkgRecExec) Venue() string { return "localpkg-rec://test" }
func (e *localPkgRecExec) RunSystem(_ context.Context, script string, _ EmitOpts) error {
	e.systemScripts = append(e.systemScripts, script)
	return nil
}
func (e *localPkgRecExec) RunUser(_ context.Context, script string, _ EmitOpts) error {
	e.userScripts = append(e.userScripts, script)
	return nil
}
func (e *localPkgRecExec) RunBuilder(context.Context, BuilderRunOpts) ([]byte, error) {
	return nil, nil
}
func (e *localPkgRecExec) PutFile(_ context.Context, _, remotePath string, _ uint32, _ bool, _ EmitOpts) error {
	e.putDests = append(e.putDests, remotePath)
	return nil
}
func (e *localPkgRecExec) GetFile(context.Context, string, bool, EmitOpts) ([]byte, error) {
	return nil, nil
}
func (e *localPkgRecExec) RunInteractive(context.Context, string) (int, error) {
	return -1, spec.ErrNotSupported
}
func (e *localPkgRecExec) RunStream(context.Context, string) (int, error) {
	return -1, spec.ErrNotSupported
}
func (e *localPkgRecExec) RunCapture(_ context.Context, _ string) (string, string, int, error) {
	// The probe script echoes "yes"/"no"; mirror that contract.
	if e.probeYes {
		return "yes", "", 0, nil
	}
	return "no", "", 0, nil
}
func (e *localPkgRecExec) Kind() string { return "localpkg-rec" }
func (e *localPkgRecExec) ResolveHome(context.Context, string) (string, error) {
	return "/home/guest", nil
}

// TestLocalPkgGlobFromDownload proves the package-file glob is DERIVED from the
// download_template URL's extension chain (the one stable signal shared by the
// download leg, the build leg, and the install leg, with no authored PkgGlob field).
func TestLocalPkgGlobFromDownload(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want string
	}{
		{"https://opencharly.github.io/charly-arch/${ARCH}/charly-${ARCH}.pkg.tar.zst", "*.pkg.tar.zst"},
		{"https://opencharly.github.io/charly-fedora/${ARCH}/charly-${ARCH}.rpm", "*.rpm"},
		{"https://opencharly.github.io/charly-debian/pool/main/c/charly/charly-${ARCH}.deb", "*.deb"},
		// No ${ARCH} placeholder but a recognizable extension.
		{"https://example.com/charly.pkg.tar.zst", "*.pkg.tar.zst"},
		// No extension → no glob (the caller errors loudly, never a silent skip).
		{"https://example.com/charly", ""},
		{"", ""},
	} {
		if got := localPkgGlobFromDownload(tc.url); got != tc.want {
			t.Errorf("localPkgGlobFromDownload(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

// TestCharlyFormatToNFPM proves the charly format-key → nFPM format-name mapping
// the dev-local-pkg build uses to invoke the release-package plugin. A format
// the plugin cannot build maps to "" (the caller errors loudly).
func TestCharlyFormatToNFPM(t *testing.T) {
	for _, tc := range []struct {
		format string
		want   string
	}{
		{"pac", "archlinux"},
		{"deb", "deb"},
		{"rpm", "rpm"},
		{"ipk", ""}, // no charly format key and no nFPM packager
		{"", ""},
	} {
		if got := charlyFormatToNFPM(tc.format); got != tc.want {
			t.Errorf("charlyFormatToNFPM(%q) = %q, want %q", tc.format, got, tc.want)
		}
	}
}

// TestGenerateLocalPkg proves the DISPOSABLE-EVAL-BED leg invokes the
// release-package plugin from the in-development binary with the
// full flag surface, and globs the output dir for the derived package glob.
func TestGenerateLocalPkg(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	lp := testPacLocalPkgDef()
	s := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: lp}
	build := &spec.LocalPkgBuildContext{Binary: fakeCharly}

	files, err := generateLocalPkg(context.Background(), s, build, false)
	if err != nil {
		t.Fatalf("generateLocalPkg: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("built files = %v, want one", files)
	}
	if base := filepath.Base(files[0]); base != "charly-2026.225.1200-1-x86_64.pkg.tar.zst" {
		t.Errorf("built file = %q, want the fake binary's package", base)
	}
	if err := CleanupBuiltPackageFiles(files); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

// TestGenerateLocalPkg_RemovesItsOutputWhenItReturnsNone proves a dry run and every failed build
// remove the output directory they created: the caller only ever receives (and removes) a
// directory that holds the returned package files.
func TestGenerateLocalPkg_RemovesItsOutputWhenItReturnsNone(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	fakeCharly := writeFakeCharly(t)
	s := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: testPacLocalPkgDef()}
	for _, c := range []struct {
		name   string
		arch   string
		dryRun bool
	}{{"dry run", "", true}, {"no package produced", "none", false}, {"build failed", "fail", false}} {
		files, _ := generateLocalPkg(context.Background(), s, &spec.LocalPkgBuildContext{Binary: fakeCharly, Arch: c.arch}, c.dryRun)
		if files != nil {
			t.Fatalf("%s: returned files %v", c.name, files)
		}
		left, err := filepath.Glob(filepath.Join(tmp, "charly-localpkg-*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(left) != 0 {
			t.Errorf("%s: left output directories %v", c.name, left)
		}
	}
}

// TestGenerateLocalPkg_DefaultsDiscovery proves the nil/partial build context discovers defaults: CalVer from
// `<binary> version`, CandyYAML from `<CandyDir>/charly.yml`, Arch from runtime.GOARCH.
func TestGenerateLocalPkg_DefaultsDiscovery(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	lp := testPacLocalPkgDef()
	s := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: lp}
	// Binary set, everything else empty → CalVer/CandyYAML/Arch discovered.
	build := &spec.LocalPkgBuildContext{Binary: fakeCharly}

	files, err := generateLocalPkg(context.Background(), s, build, false)
	if err != nil {
		t.Fatalf("generateLocalPkg with defaults discovery: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("built files = %v, want one", files)
	}
	if err := CleanupBuiltPackageFiles(files); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

// TestGenerateLocalPkg_BuildsTheStepsVariant proves a check instance builds the variant that
// names the installed package (D-CHK-4, D-CANDY-6): the step's variant reaches the package build.
func TestGenerateLocalPkg_BuildsTheStepsVariant(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	s := &LocalPkgInstallStep{PackageName: "charly-full", Variant: "full", CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: testPacLocalPkgDef()}
	files, err := generateLocalPkg(context.Background(), s, &spec.LocalPkgBuildContext{Binary: fakeCharly}, false)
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
		t.Errorf("release-package got --variant %q, want full", got)
	}
}

// TestGenerateLocalPkg_Errors proves the loud-failure contract: a format the
// plugin cannot build, a plugin that produces no matching files, and a plugin
// that fails all error — never a silent skip.
func TestGenerateLocalPkg_Errors(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	lp := testPacLocalPkgDef()

	// No nFPM format for the charly format key.
	noFormat := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "ipk", LocalPkg: lp}
	if _, err := generateLocalPkg(context.Background(), noFormat, &spec.LocalPkgBuildContext{Binary: fakeCharly}, false); err == nil {
		t.Error("format with no nFPM mapping should error")
	}

	// Plugin runs but produces no matching files (--arch none).
	noFiles := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: lp}
	if _, err := generateLocalPkg(context.Background(), noFiles, &spec.LocalPkgBuildContext{Binary: fakeCharly, Arch: "none"}, false); err == nil {
		t.Error("plugin producing no matching files should error")
	}

	// Plugin exits non-zero (--arch fail).
	failing := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: lp}
	if _, err := generateLocalPkg(context.Background(), failing, &spec.LocalPkgBuildContext{Binary: fakeCharly, Arch: "fail"}, false); err == nil {
		t.Error("failing plugin should error")
	}

	// DryRun: logs the plan, never shells out. (Format validation still runs
	// before the dry-run check — a dry-run must surface an unmappable format.)
	if files, err := generateLocalPkg(context.Background(), noFiles, &spec.LocalPkgBuildContext{Binary: fakeCharly}, true); err != nil || files != nil {
		t.Errorf("dry-run = (%v, %v), want (nil, nil)", files, err)
	}
}

// TestVenueHasPkgManager confirms the gate runs the format's config-driven probe
// (LocalPkgDef.Probe), treating only an exact "yes" as supported; DryRun assumes
// true; a nil LocalPkgDef gates false (never assume a target can take a package).
func TestVenueHasPkgManager(t *testing.T) {
	lp := testPacLocalPkgDef()
	yes := &localPkgRecExec{probeYes: true}
	if !VenueHasPkgManager(context.Background(), yes, lp, EmitOpts{}) {
		t.Error("venue reporting the package manager present should gate true")
	}
	no := &localPkgRecExec{probeYes: false}
	if VenueHasPkgManager(context.Background(), no, lp, EmitOpts{}) {
		t.Error("venue without the package manager should gate false")
	}
	// DryRun assumes true regardless of the probe (planner shows what it WOULD do).
	if !VenueHasPkgManager(context.Background(), no, lp, EmitOpts{DryRun: true}) {
		t.Error("DryRun should assume the package manager present")
	}
	// Nil LocalPkgDef → false even on DryRun (no format config = nothing to do).
	if VenueHasPkgManager(context.Background(), yes, nil, EmitOpts{DryRun: true}) {
		t.Error("nil LocalPkgDef should gate false")
	}
}

// TestExecLocalPkgInstall_SkipsUnsupported proves an unsupported venue is a
// clean no-op: no download, no build, no transfer, no install — the candy's
// curl/COPY task installs it instead.
func TestExecLocalPkgInstall_SkipsUnsupported(t *testing.T) {
	exec := &localPkgRecExec{}
	s := &LocalPkgInstallStep{PackageName: "charly", CandyName: "charly", Format: "pac", LocalPkg: testPacLocalPkgDef()}
	if err := ExecLocalPkgInstall(context.Background(), exec, s, false /* supported */, "host", EmitOpts{}); err != nil {
		t.Fatalf("unsupported venue should be a clean no-op, got %v", err)
	}
	if len(exec.systemScripts) != 0 || len(exec.putDests) != 0 {
		t.Errorf("unsupported venue must not install anything: systemScripts=%v putDests=%v", exec.systemScripts, exec.putDests)
	}
}

// TestExecLocalPkgInstall_SkipsNilLocalPkg proves a step with no resolved
// LocalPkg config (target distro declares no localpkg-capable format) is a clean
// no-op even when the venue is reported supported.
func TestExecLocalPkgInstall_SkipsNilLocalPkg(t *testing.T) {
	exec := &localPkgRecExec{}
	s := &LocalPkgInstallStep{PackageName: "charly", CandyName: "charly"} // LocalPkg nil
	if err := ExecLocalPkgInstall(context.Background(), exec, s, true, "host", EmitOpts{}); err != nil {
		t.Fatalf("nil LocalPkg should be a clean no-op, got %v", err)
	}
	if len(exec.systemScripts) != 0 || len(exec.putDests) != 0 {
		t.Errorf("nil LocalPkg must not install anything: systemScripts=%v putDests=%v", exec.systemScripts, exec.putDests)
	}
}

// TestExecLocalPkgInstall_DevBuildsAndInstalls proves the DISPOSABLE-EVAL-BED
// leg builds the IN-DEVELOPMENT package via the release-package plugin (fake
// binary) and ships it through the same transfer+install leg.
func TestExecLocalPkgInstall_DevBuildsAndInstalls(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	exec := &localPkgRecExec{}
	s := &LocalPkgInstallStep{PackageName: "charly", CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: testPacLocalPkgDef()}
	opts := EmitOpts{DevLocalPkg: true, LocalPkgBuild: &spec.LocalPkgBuildContext{Binary: fakeCharly}}
	if err := ExecLocalPkgInstall(context.Background(), exec, s, true /* supported */, "vm:check-fedora-vm", opts); err != nil {
		t.Fatalf("dev-local-pkg install: %v", err)
	}
	if len(exec.putDests) != 1 || !strings.HasPrefix(exec.putDests[0], localPkgGuestStage) {
		t.Errorf("package not staged under %s: %v", localPkgGuestStage, exec.putDests)
	}
	wantCmd := "pacman -U --noconfirm " + localPkgGuestStage + "/*.pkg.tar.zst"
	if len(exec.systemScripts) != 1 || strings.TrimSpace(exec.systemScripts[0]) != wantCmd {
		t.Errorf("install command = %v, want rendered %q", exec.systemScripts, wantCmd)
	}
}

// TestExecLocalPkgInstall_DevFailureIsFatal proves a bed whose in-development
// package build fails is a HARD error — a bed must never silently skip the
// localpkg install and claim success (the regression the DevLocalPkg flag
// exists to close).
func TestExecLocalPkgInstall_DevFailureIsFatal(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	exec := &localPkgRecExec{}
	s := &LocalPkgInstallStep{PackageName: "charly", CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: testPacLocalPkgDef()}
	opts := EmitOpts{DevLocalPkg: true, LocalPkgBuild: &spec.LocalPkgBuildContext{Binary: fakeCharly, Arch: "fail"}}
	err := ExecLocalPkgInstall(context.Background(), exec, s, true /* supported */, "vm:check-fedora-vm", opts)
	if err == nil {
		t.Fatal("a bed whose in-development package build fails returned nil — the bed would install nothing and claim success")
	}
	for _, want := range []string{"dev-local-pkg", "charly"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to name %q so the cause is readable at the point of failure", err, want)
		}
	}
	if len(exec.systemScripts) != 0 || len(exec.putDests) != 0 {
		t.Errorf("a failed bed localpkg install must not have installed anything: systemScripts=%v putDests=%v", exec.systemScripts, exec.putDests)
	}
}

// TestTransferAndInstallPkgs proves the shared transfer+install leg stages the
// dir, PutFiles each package, and renders the format's CONFIG-DRIVEN install
// command (LocalPkgDef.InstallTemplate) against the staging glob DERIVED from
// the download_template — venue-agnostic.
func TestTransferAndInstallPkgs(t *testing.T) {
	exec := &localPkgRecExec{}
	lp := testPacLocalPkgDef()
	pkgs := []string{"/tmp/build/charly-2026.225.1200-1-x86_64.pkg.tar.zst"}
	if err := TransferAndInstallPkgs(context.Background(), exec, lp, pkgs, EmitOpts{}); err != nil {
		t.Fatalf("TransferAndInstallPkgs: %v", err)
	}
	if len(exec.putDests) != 1 || !strings.HasPrefix(exec.putDests[0], localPkgGuestStage) {
		t.Errorf("package not staged under %s: %v", localPkgGuestStage, exec.putDests)
	}
	// The install command is rendered from the config template against the
	// DERIVED glob, not hardcoded.
	wantCmd := "pacman -U --noconfirm " + localPkgGuestStage + "/*.pkg.tar.zst"
	if len(exec.systemScripts) != 1 || strings.TrimSpace(exec.systemScripts[0]) != wantCmd {
		t.Errorf("install command = %v, want rendered %q", exec.systemScripts, wantCmd)
	}
	// No packages → error (caller bug, never a silent skip).
	if err := TransferAndInstallPkgs(context.Background(), exec, lp, nil, EmitOpts{}); err == nil {
		t.Error("TransferAndInstallPkgs(nil pkgs) should error")
	}
	// Nil LocalPkgDef → error.
	if err := TransferAndInstallPkgs(context.Background(), exec, nil, pkgs, EmitOpts{}); err == nil {
		t.Error("TransferAndInstallPkgs(nil LocalPkgDef) should error")
	}
	// No download_template → no derivable glob → error.
	noGlob := &LocalPkgDef{InstallTemplate: lp.InstallTemplate, Probe: lp.Probe}
	if err := TransferAndInstallPkgs(context.Background(), exec, noGlob, pkgs, EmitOpts{}); err == nil {
		t.Error("TransferAndInstallPkgs(no download_template) should error")
	}
}

// TestBuildDepPkgsOnHost_DryRunAndEmpty proves the dep-builder leg validates its
// inputs (empty packages is a no-op; a missing image, definition or package output errors
// rather than silently building) and honors DryRun (no shell-out). The package directory and
// glob are the package output the builder plugin declared (BuilderStep.Package), never a hard-coded
// path.
func TestBuildDepPkgsOnHost_DryRunAndEmpty(t *testing.T) {
	bDef := &BuilderDef{}
	pkg := &spec.BuilderPackage{Format: "pac", Dir: "/tmp/aur-pkgs/c", Glob: "*.pkg.tar.zst"}
	// Empty packages → (nil, nil): a no-op, never an error.
	if pkgs, err := BuildDepPkgsOnHost(context.Background(), "aur", "c", bDef, pkg, "arch-builder", nil, "/src", nil, nil, EmitOpts{}); err != nil || pkgs != nil {
		t.Errorf("empty packages = (%v, %v), want (nil, nil)", pkgs, err)
	}
	// DryRun: logs the plan, never shells out.
	if pkgs, err := BuildDepPkgsOnHost(context.Background(), "aur", "c", bDef, pkg, "arch-builder", []string{"qemu-full"}, "/src", nil, nil, EmitOpts{DryRun: true}); err != nil || pkgs != nil {
		t.Errorf("dry-run = (%v, %v), want (nil, nil)", pkgs, err)
	}
	// Empty builder image → error.
	if _, err := BuildDepPkgsOnHost(context.Background(), "aur", "c", bDef, pkg, "", []string{"qemu-full"}, "/src", nil, nil, EmitOpts{}); err == nil {
		t.Error("BuildDepPkgsOnHost(empty builder image) should error")
	}
	// Nil builder definition → error.
	if _, err := BuildDepPkgsOnHost(context.Background(), "aur", "c", nil, pkg, "arch-builder", []string{"qemu-full"}, "/src", nil, nil, EmitOpts{}); err == nil {
		t.Error("BuildDepPkgsOnHost(nil builder def) should error")
	}
	// A builder that declared no package output → error, never a guessed directory.
	if _, err := BuildDepPkgsOnHost(context.Background(), "aur", "c", bDef, nil, "arch-builder", []string{"qemu-full"}, "/src", nil, nil, EmitOpts{}); err == nil {
		t.Error("BuildDepPkgsOnHost(no package output) should error")
	}
}

// The host builder template renders the candy's own package directory, so two candies applied
// to one venue never share a package directory.
func TestRenderBuilderScriptCarriesThePackageDir(t *testing.T) {
	s := &BuilderStep{Builder: "aur", CandyName: "kde-shell",
		Package:    &spec.BuilderPackage{Format: "pac", Dir: "/tmp/aur-pkgs/kde-shell", Glob: "*.pkg.tar.zst"},
		BuilderDef: &BuilderDef{Phases: &spec.PhaseSet{Install: &spec.PhaseTemplates{Host: "mkdir -p {{.PkgDir}}\n"}}},
	}
	script, err := RenderBuilderScript(s, "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if script != "mkdir -p /tmp/aur-pkgs/kde-shell\n" {
		t.Errorf("host script = %q, want the candy's own package dir", script)
	}
}

func TestCleanupBuiltPackageFilesIsScopedAndIdempotent(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	dir, err := os.MkdirTemp("", "charly-localpkg-")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "charly.pkg.tar.zst")
	if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	proc.RegisterTempCleanup(dir)
	if err := CleanupBuiltPackageFiles([]string{file}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("artifact directory survived cleanup: %v", err)
	}
	if err := CleanupBuiltPackageFiles([]string{file}); err != nil {
		t.Fatalf("idempotent cleanup: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "important.pkg.tar.zst")
	if err := CleanupBuiltPackageFiles([]string{outside}); err == nil {
		t.Fatal("cleanup accepted a path outside the Charly temp namespaces")
	}
}

// RenderLocalPkgImageInstall: a format with no download_template (or no LocalPkg at all) has no
// package-file contract, so it renders nothing.
func TestRenderLocalPkgImageInstall_EmptyDownloadTemplateNoop(t *testing.T) {
	// Nil LocalPkg → "".
	if got, err := RenderLocalPkgImageInstall(&LocalPkgInstallStep{CandyName: "charly"}, nil, "", ""); err != nil || got != "" {
		t.Errorf("nil LocalPkg = (%q, %v), want (\"\", nil)", got, err)
	}
	// Empty download_template → "".
	lp := &LocalPkgDef{InstallTemplate: "pacman -U --noconfirm {{.StageDir}}/{{.Glob}}", Probe: "command -v pacman"}
	s := &LocalPkgInstallStep{CandyName: "charly", Format: "pac", LocalPkg: lp}
	if got, err := RenderLocalPkgImageInstall(s, nil, "", ""); err != nil || got != "" {
		t.Errorf("empty download_template = (%q, %v), want (\"\", nil)", got, err)
	}
}

// RenderLocalPkgImageInstall: a check instance builds
// the package under test via the release-package plugin (fake binary),
// stages it into the image build context, and emits a COPY + the same
// dep-resolving install.
func TestRenderLocalPkgImageInstall_DevBuildsAndCopies(t *testing.T) {
	fakeCharly := writeFakeCharly(t)
	lp := testPacLocalPkgDef()
	s := &LocalPkgInstallStep{CandyName: "charly", CandyDir: t.TempDir(), Format: "pac", LocalPkg: lp}
	imageDir := t.TempDir()
	build := &spec.LocalPkgBuildContext{Binary: fakeCharly}

	got, err := RenderLocalPkgImageInstall(s, build, imageDir, "charly-arch")
	if err != nil {
		t.Fatalf("dev render: %v", err)
	}
	if !strings.Contains(got, "COPY ") || !strings.Contains(got, "pacman -U --noconfirm") {
		t.Errorf("dev mode must COPY the built package + install via the template; got:\n%s", got)
	}
	// The built package was staged into the image build context.
	staged := filepath.Join(imageDir, "_localpkg", "charly", "charly-2026.225.1200-1-x86_64.pkg.tar.zst")
	if _, err := os.Stat(staged); err != nil {
		t.Errorf("built package not staged at %s: %v", staged, err)
	}
}

// RenderLocalPkgImageInstall: a DISPOSABLE check bed whose in-development
// package build FAILS is a HARD ERROR — it must NEVER silently fall back to the
// published release (R4: no black-magic fallback that would let a bed test a
// stale binary).
func TestRenderLocalPkgImageInstall_DevFailureHardErrors(t *testing.T) {
	lp := testPacLocalPkgDef()
	s := &LocalPkgInstallStep{
		CandyName: "charly",
		Format:    "pac",
		CandyDir:  t.TempDir(),
		LocalPkg:  lp,
	}
	// A binary that cannot run (missing) with a pinned CalVer (so the failure is
	// the release-package invocation, not the version probe).
	build := &spec.LocalPkgBuildContext{Binary: "/no/such/binary", CalVer: "2026.225.1200"}
	_, err := RenderLocalPkgImageInstall(s, build, t.TempDir(), "charly-arch")
	if err == nil {
		t.Fatalf("dev-local-pkg with a failing build must HARD ERROR (no silent fallback to the release); got nil")
	}
	if !strings.Contains(err.Error(), "dev-local-pkg") {
		t.Errorf("dev-mode error should name dev-local-pkg; got: %v", err)
	}
}

// writeProjectFile creates the charly.yml of dir (with parents) holding body — the scaffolding for the
// project trees the child-scope test needs.
func writeProjectFile(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeFakeCharlyScoped wraps writeFakeCharly's package-building fake with the SCOPE GATE the
// real CLI applies before it ever reaches the packaging work, so a test can assert the child's
// invocation instead of only its output. The gate mirrors three real mechanisms:
//
//   - `release-package` is an out-of-process COMMAND plugin whose word enters the Kong grammar
//     only by pre-scanning the candies of the child's OWN project, so a project that declares no
//     such candy rejects the verb outright (`unexpected argument release-package`);
//   - CHARLY_PROJECT_DIR and CHARLY_PROJECT_REPO are mutually exclusive — a child handed both
//     exits before it parses anything;
//   - the child chdirs into its project, so a path argument still relative on arrival names a
//     different file there than the parent meant.
//
// It delegates to the plain fake for the actual build, so the two share one implementation.
func writeFakeCharlyScoped(t *testing.T) string {
	t.Helper()
	plain := writeFakeCharly(t)
	dir := t.TempDir()
	script := `#!/bin/sh
# fake charly with the CLI's project-scope gate in front of the plain fake.
if [ -n "$CHARLY_PROJECT_REPO" ] && [ -n "$CHARLY_PROJECT_DIR" ]; then
  echo "charly: --repo and --dir are mutually exclusive" >&2
  exit 2
fi
proj="${CHARLY_PROJECT_DIR:-$PWD}"
for arg in "$@"; do
  case "$arg" in
    --candy|--binary|--out) expect_path=1; continue ;;
  esac
  if [ "$expect_path" = 1 ]; then
    expect_path=0
    case "$arg" in
      /*) ;;
      *) echo "charly: relative path argument $arg (cwd $PWD)" >&2; exit 2 ;;
    esac
  fi
done
if [ "$1" = "release-package" ] && [ ! -f "$proj/candy/generate-packages/charly.yml" ]; then
  echo "charly: error: unexpected argument release-package" >&2
  exit 1
fi
exec "` + plain + `" "$@"
`
	path := filepath.Join(dir, "charly")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestGenerateLocalPkg_ChildRunsInCandysProject is the regression guard for the packaging child's
// project scope. Each case reproduces a parent state that a real bed run leaves behind, and proves
// the child is nonetheless run under the project that OWNS the candy it is packaging, with the
// inherited scope stripped and every path argument absolute.
//
// Before the fix the child inherited CHARLY_PROJECT_DIR (and cwd) from the parent, so on every bed
// whose image composes candy/charly from a box submodule the word `release-package` was never in
// the child's grammar and --dev-local-pkg died at image-build time with
// `charly: error: unexpected argument release-package`.
func TestGenerateLocalPkg_ChildRunsInCandysProject(t *testing.T) {
	cases := []struct {
		name string
		// dirEnv/repoEnv are the parent's project-scope environment; cwdIsSubmodule says whether
		// the parent had already chdir'd into the box submodule (main() chdirs on -C/--dir).
		dirEnv, repoEnv string
		cwdIsSubmodule  bool
	}{
		// `charly -C box/cachyos check run <bed>` from the superproject root: main() sets the env
		// from the flag and chdirs. This is the reported failure — the child looked for its verb
		// in a submodule that vendors no candies.
		{name: "dir flag and chdir", dirEnv: "submodule", cwdIsSubmodule: true},
		// cwd genuinely elsewhere: the env names the submodule while the process sits somewhere
		// unrelated, so neither source can be trusted to name the candy's project.
		{name: "dir env with unrelated cwd", dirEnv: "submodule"},
		// `cd box/cachyos && charly check run <bed>`: no env at all, scope carried by cwd alone.
		{name: "cwd only", cwdIsSubmodule: true},
		// A --repo parent: both variables present in the child would abort it on
		// "--repo and --dir are mutually exclusive" the moment we set a dir of our own.
		{name: "repo env", repoEnv: "opencharly/charly", cwdIsSubmodule: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The project that owns the charly candy AND declares the release-package command
			// plugin.
			owner := t.TempDir()
			writeProjectFile(t, owner, "discover:\n    - path: candy\n")
			writeProjectFile(t, filepath.Join(owner, "candy", "generate-packages"), "generate-packages:\n")
			candyDir := filepath.Join(owner, "candy", "charly")
			writeProjectFile(t, candyDir, "charly:\n")

			// The box submodule the bed is actually being built from: a project of its own,
			// vendoring no candies — so it declares no command plugin and cannot serve the verb.
			submodule := t.TempDir()
			writeProjectFile(t, submodule, "boxes:\n")

			cwd := t.TempDir() // "genuinely elsewhere" unless the case chdirs into the submodule
			if tc.cwdIsSubmodule {
				cwd = submodule
			}
			relCandy, err := filepath.Rel(cwd, filepath.Join(candyDir, spec.UnifiedFileName))
			if err != nil {
				t.Fatal(err)
			}

			// The parent's state at the moment it spawns the child.
			t.Chdir(cwd)
			t.Setenv(spec.ProjectDirEnv, "")
			t.Setenv(spec.ProjectRepoEnv, "")
			if tc.dirEnv != "" {
				t.Setenv(spec.ProjectDirEnv, submodule)
			}
			if tc.repoEnv != "" {
				t.Setenv(spec.ProjectRepoEnv, tc.repoEnv)
			}

			s := &LocalPkgInstallStep{CandyName: "charly", CandyDir: candyDir, Format: "pac", LocalPkg: testPacLocalPkgDef()}
			// CandyYAML relative to the parent's cwd — it must reach the child absolute, because
			// the child resolves its own project and chdirs away from here.
			build := &spec.LocalPkgBuildContext{Binary: writeFakeCharlyScoped(t), CandyYAML: relCandy}

			files, err := generateLocalPkg(context.Background(), s, build, false)
			if err != nil {
				t.Fatalf("generateLocalPkg from a box-submodule parent scope: %v", err)
			}
			if len(files) != 1 {
				t.Fatalf("built files = %v, want one", files)
			}
			if err := CleanupBuiltPackageFiles(files); err != nil {
				t.Fatalf("cleanup: %v", err)
			}
		})
	}
}

// TestCandyProjectDir proves the scope resolution itself: the nearest ANCESTOR holding a
// charly.yml wins, the candy's own manifest never counts as its project, and a candy with no
// enclosing project resolves to "" (the child then runs with no project scope at all rather than
// inheriting the parent's).
func TestCandyProjectDir(t *testing.T) {
	root := t.TempDir()
	writeProjectFile(t, root, "boxes:\n")
	candyDir := filepath.Join(root, "candy", "charly")
	writeProjectFile(t, candyDir, "charly:\n")
	if got := candyProjectDir(filepath.Join(candyDir, spec.UnifiedFileName)); got != root {
		t.Errorf("candyProjectDir = %q, want %q", got, root)
	}

	// A nested project (a worktree, or a submodule with its own charly.yml) wins over the outer one.
	inner := filepath.Join(root, "box", "cachyos")
	writeProjectFile(t, inner, "boxes:\n")
	innerCandy := filepath.Join(inner, "candy", "local-thing")
	writeProjectFile(t, innerCandy, "local-thing:\n")
	if got := candyProjectDir(filepath.Join(innerCandy, spec.UnifiedFileName)); got != inner {
		t.Errorf("candyProjectDir nested = %q, want %q", got, inner)
	}

	// No enclosing project.
	orphan := t.TempDir()
	writeProjectFile(t, orphan, "orphan:\n")
	// CONTROL THE PREMISE (opencharly/sdk#366). `candyProjectDir` walks all the way to the
	// filesystem root, and `t.TempDir()` lives in the host's temp root — so the answer is ""
	// only when NOTHING in that ancestry is a project. A stray `charly.yml` anywhere above the
	// temp dir (a leftover /tmp/charly.yml, say) makes the walk correctly return its directory,
	// and the old absolute assertion then failed on a host the code was behaving correctly on:
	//
	//	candyProjectDir orphan = "/tmp", want ""
	//
	// Assert the property the function actually guarantees in either environment, and keep the
	// exact "" form when the ancestry really is project-free. The nearest-ancestor behaviour is
	// covered deterministically by the two fixture cases above, which the host cannot perturb.
	got := candyProjectDir(filepath.Join(orphan, spec.UnifiedFileName))
	if got == "" {
		// the project-free ancestry case: nothing to add, the branch is covered
	} else {
		if rel, err := filepath.Rel(got, orphan); err != nil || strings.HasPrefix(rel, "..") {
			t.Errorf("candyProjectDir orphan = %q, want \"\" or an ancestor of %q", got, orphan)
		}
		if st, err := os.Stat(filepath.Join(got, spec.UnifiedFileName)); err != nil || st.IsDir() {
			t.Errorf("candyProjectDir orphan = %q, which carries no %s", got, spec.UnifiedFileName)
		}
	}
}

// devPackagingNode is a charly-packaging node (D-CANDY-11) whose family builds `charly` and
// `charly-full`, rooted at dir.
func devPackagingNode(dir string) CandyModel {
	return testCandy("charly-packaging", spec.CandyModel{
		Packaging: &spec.Packaging{Name: "charly", Variant: map[string]*spec.PackagingVariant{"charly": {}, "full": {}}},
		SourceDir: dir,
	}, spec.CandyView{})
}

// TestCompile_CheckInstanceInstallsTheBuildUnderTest is D-CHK-4 at the compile: a candy that
// installs a package the charly-packaging node names — its name, or <name>-<variant> — gets a
// LocalPkgInstallStep built in the node's own project, and the repo install leaves that package
// out while keeping the repo and the candy's other packages. Outside a check instance (no node)
// every package comes from its repository and no step is compiled.
func TestCompile_CheckInstanceInstallsTheBuildUnderTest(t *testing.T) {
	img := &ResolvedBox{ResolvedBox: spec.ResolvedBox{
		Name: "test-img", Pkg: "deb", Distro: []string{"debian"},
	}, DistroDef: &spec.ResolvedDistro{
		Format: map[string]*spec.Format{
			"deb": {LocalPkg: &spec.LocalPkg{
				DownloadTemplate: "https://opencharly.github.io/charly-debian/charly_${ARCH}.deb",
				InstallTemplate:  "apt-get install -y {{.StageDir}}/{{.Glob}}",
				Probe:            "command -v apt-get",
			}},
		},
	}}
	repo := []map[string]any{{"name": "charly", "url": "https://opencharly.github.io/charly-debian"}}
	installs := func(pkgs ...string) CandyModel {
		return testCandy("charly", spec.CandyModel{
			TagSections: map[string]spec.TagPkgConfig{"debian": {Package: pkgs, Raw: map[string]any{"repo": repo}}},
			SourceDir:   "/layer-charly",
		}, spec.CandyView{})
	}
	packagesOf := func(steps []InstallStep) []string {
		t.Helper()
		if len(steps) != 1 {
			t.Fatalf("system package steps = %d, want 1", len(steps))
		}
		sp, ok := steps[0].(*SystemPackagesStep)
		if !ok {
			t.Fatalf("step = %#v, want *SystemPackagesStep", steps[0])
		}
		return sp.Packages
	}
	candy := installs("charly", "tailscale")

	// Outside a check instance: the repo installs the published package; no localpkg step.
	if step := CompileLocalPkgStep(candy, img, HostContext{}); step != nil {
		t.Errorf("CompileLocalPkgStep outside a check instance = %#v, want nil", step)
	}
	if got := packagesOf(CompileSystemPackageSteps(candy, img, HostContext{})); !slices.Equal(got, []string{"charly", "tailscale"}) {
		t.Errorf("repo packages outside a check instance = %v, want [charly tailscale]", got)
	}

	// A check instance: the build under test installs through the localpkg step, built in the
	// packaging node's project, and the repo install keeps everything else.
	bed := HostContext{DevPackaging: devPackagingNode("/charly/packaging")}
	step, ok := CompileLocalPkgStep(candy, img, bed).(*LocalPkgInstallStep)
	if !ok {
		t.Fatalf("check-instance CompileLocalPkgStep = %#v, want a LocalPkgInstallStep", step)
	}
	if step.PackageName != "charly" || step.Variant != "charly" || step.CandyDir != "/charly/packaging" || step.CandyName != "charly" {
		t.Errorf("step = %+v, want package charly, variant charly, built in /charly/packaging for candy charly", step)
	}
	if got := packagesOf(CompileSystemPackageSteps(candy, img, bed)); !slices.Equal(got, []string{"tailscale"}) {
		t.Errorf("check-instance repo packages = %v, want [tailscale] (charly comes from the build, once)", got)
	}
	// The section's repositories stay configured (D-CHK-4), marked as the build under test's so
	// the format's template keeps them from replacing it; an operator compile marks nothing.
	repoMarked := func(steps []InstallStep) bool {
		t.Helper()
		sp := steps[0].(*SystemPackagesStep)
		blocks := toMapSlice(sp.RawInstallContext["repo"])
		return len(blocks) == 1 && blocks[0]["build_under_test"] == true && blocks[0]["name"] == "charly"
	}
	if !repoMarked(CompileSystemPackageSteps(candy, img, bed)) {
		t.Error("check-instance section repo is not marked build_under_test")
	}
	if repoMarked(CompileSystemPackageSteps(candy, img, HostContext{})) {
		t.Error("operator section repo is marked build_under_test")
	}

	// A variant package is the node's too, and a pinned spelling matches its bare name.
	full, ok := CompileLocalPkgStep(installs("charly-full=2026.268.1917"), img, bed).(*LocalPkgInstallStep)
	if !ok || full.PackageName != "charly-full" || full.Variant != "full" {
		t.Fatalf("variant step = %#v, want package charly-full built from variant full", full)
	}
	// A candy whose only package is the build keeps its section's step, now with no package —
	// the same shape a repo-only section compiles to.
	if got := packagesOf(CompileSystemPackageSteps(installs("charly-full=2026.268.1917"), img, bed)); len(got) != 0 {
		t.Errorf("repo packages for a candy whose only package is the build = %v, want none", got)
	}

	// A package the node does not build stays the repository's.
	if step := CompileLocalPkgStep(installs("tailscale"), img, bed); step != nil {
		t.Errorf("CompileLocalPkgStep for a package the node does not build = %#v, want nil", step)
	}
}

// TestDevPackagingNode_IsTheRunningReleasesNode pins the lookup to the ref the check instance
// added (D-CHK-4): the node the envelope holds under github.com/opencharly/charly/packaging, even
// when an older release of another repository still declares a packaging section.
func TestDevPackagingNode_IsTheRunningReleasesNode(t *testing.T) {
	const key = "github.com/opencharly/charly/packaging"
	node := devPackagingNode("/charly/packaging")
	stale := devPackagingNode("/cache/layer-charly@v2026.328.0806")
	got, err := DevPackagingNode(map[string]CandyModel{"charly-packaging": node, key: node, "github.com/opencharly/layer-charly/charly": stale})
	if err != nil || got != node {
		t.Fatalf("DevPackagingNode = %v, %v; want the node under %s", got, err, key)
	}
	if _, err := DevPackagingNode(map[string]CandyModel{"charly-packaging": node}); err == nil {
		t.Errorf("DevPackagingNode without %s = nil error, want one", key)
	}
	plain := testCandy("charly-packaging", spec.CandyModel{}, spec.CandyView{})
	if _, err := DevPackagingNode(map[string]CandyModel{key: plain}); err == nil {
		t.Error("DevPackagingNode for a node with no packaging section = nil error, want one")
	}
}

// TestCompileLocalPkgStep_CarriesNoDeadEffectiveVersion is sdk#315's regression guard. The
// step's Version field lost its only writer when sdk#313 removed
// deploykit.ComputeEffectiveVersions, and nothing READS it either: the step's package is built
// from the running binary (generateLocalPkg), whose version is that binary's. The dead assignment is deleted, so a box
// still carrying an EffectiveVersion must not leak it onto the step. This test FAILS before
// that deletion (the fixture box's version lands on the step) and passes after it — the
// removal is pinned so the vestige cannot be silently reinstated.
func TestCompileLocalPkgStep_CarriesNoDeadEffectiveVersion(t *testing.T) {
	img := &ResolvedBox{ResolvedBox: spec.ResolvedBox{
		Name: "test-img", Pkg: "pac", Distro: []string{"arch"},
		EffectiveVersion: "2026.268.1917",
	}, DistroDef: &spec.ResolvedDistro{
		Format: map[string]*spec.Format{
			"pac": {LocalPkg: &spec.LocalPkg{
				DownloadTemplate: "https://example.invalid/${ARCH}/charly-${ARCH}.pkg.tar.zst",
				InstallTemplate:  "pacman -U --noconfirm {{.StageDir}}/{{.Glob}}",
				Probe:            "command -v pacman",
			}},
		},
	}}
	candy := testCandy("charly", spec.CandyModel{
		TagSections: map[string]spec.TagPkgConfig{"arch": {Package: []string{"charly"}}},
	}, spec.CandyView{})

	step := CompileLocalPkgStep(candy, img, HostContext{DevPackaging: devPackagingNode("/charly/packaging")})
	if step == nil {
		t.Fatal("check-instance CompileLocalPkgStep = nil, want a *LocalPkgInstallStep")
	}
	lps, ok := step.(*LocalPkgInstallStep)
	if !ok {
		t.Fatalf("step = %#v, want *LocalPkgInstallStep", step)
	}
	// The dead version field is GONE, not merely empty: opencharly/spec#208 removed
	// spec.LocalPkgInstallStep.Version (and its view round-trip) as the spec half of the
	// retirement tracked by ISSUE opencharly/sdk#315 — and the field's only writer was
	// already lost before that, in sdk#313 (which removed config/schema versioning), so
	// nothing had populated it since. Asserted STRUCTURALLY so this guard survives
	// the removal it pins — a reinstated `Version:` assignment is now a compile error,
	// which is the strongest form of the same guarantee, and this reflection check keeps
	// the vestige from creeping back as a field without a writer.
	if f, present := reflect.TypeOf(*lps).FieldByName("Version"); present {
		t.Errorf("LocalPkgInstallStep regained a %s field (off=%d, type=%s) — ISSUE sdk#315 / spec#208 retired it: its writer was already lost in sdk#313 and the step's package is built from the running binary", f.Name, f.Offset, f.Type)
	}
}

// TestPackageFormatForNFPM proves the inverse mapping over the real nFPM formats: an
// nFPM format no candy can declare packages for (msix) inverts to "", never to a format.
func TestPackageFormatForNFPM(t *testing.T) {
	for _, tc := range []struct {
		nfpm string
		want string
	}{
		{"archlinux", "pac"},
		{"deb", "deb"},
		{"rpm", "rpm"},
		{"msix", ""},
		{"ipk", ""},
		{"", ""},
	} {
		if got := PackageFormatForNFPM(tc.nfpm); got != tc.want {
			t.Errorf("PackageFormatForNFPM(%q) = %q, want %q", tc.nfpm, got, tc.want)
		}
	}
}

// TestIsPackageFormatClassifiesTheFormatVocabulary proves the classifier over the
// formats the embedded vocabulary declares: pac, deb and rpm are format-level, and an
// `apk:` distro section — or any key no vocabulary names — is not a format.
func TestIsPackageFormatClassifiesTheFormatVocabulary(t *testing.T) {
	for _, f := range []string{"pac", "deb", "rpm"} {
		if !IsPackageFormat(f) {
			t.Errorf("IsPackageFormat(%q) = false; %q is a charly package format", f, f)
		}
	}
	for _, f := range []string{"apk", "ipk", ""} {
		if IsPackageFormat(f) {
			t.Errorf("IsPackageFormat(%q) = true; no charly vocabulary names it as a format", f)
		}
	}
}
