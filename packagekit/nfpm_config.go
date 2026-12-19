package packagekit

// nfpm_config.go — build nfpm.Info structs (struct-direct, no yaml round-trip)
// from the packaging section + the build inputs. Contents = the binary at
// /usr/bin/charly + the variant's plugins at /usr/lib/charly/plugins/ (+ their
// .providers manifests) + the generated system configuration at
// /etc/charly/charly.yml when the build is handed one.

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/goreleaser/nfpm/v2"
	"github.com/goreleaser/nfpm/v2/files"
	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
)

// BuildOptions is the input to a package build: the binary + plugins to package,
// the version/arch/variant, the formats, and the signing keys.
type BuildOptions struct {
	Binary     string   // the charly binary to package
	PluginsDir string   // the plugins dir to package
	Version    string   // the CalVer
	Release    string   // the package release (pkgrel) for a REPUBLISH; "" keeps nFPM's own naming (no suffix for deb, -1 for rpm/archlinux)
	Arch       string   // GOARCH name (amd64/arm64)
	Variant    string   // the variant name ("" = the format's default)
	OS         string   // the target OS family the variant plugins' packages resolve for ("" = OS-agnostic declarations only, see PluginDepends)
	Formats    []string // the nFPM formats to build
	Out        string   // the output dir
	SigningKey string   // deb/rpm GPG key file (passphrase via NFPM_PASSPHRASE)
	MSIXPFX    string   // msix PFX cert file (passphrase via NFPM_MSIX_PASSPHRASE)
	MSIXLogo   string   // msix logo file (required by the msix packager)
	// SystemConfig is the generated system configuration the package installs at /etc/charly/charly.yml
	// (D-PLUG-5): the top-level `plugin:` map of the plugins every project's registry holds. "" ships none;
	// msix (Windows) has no /etc and ships none.
	SystemConfig string
}

// BuildInfo constructs the nfpm.Info for one (format, variant) from the packaging
// section + the build options, and returns a release that removes the files it
// staged for the package (the systemd units); the caller runs it once the package
// is written. A variant naming a plugin absent from the plugins
// dir fails loudly (R4 — never a silently-dropped plugin).
func BuildInfo(pkg *spec.Packaging, format string, opts BuildOptions) (info *nfpm.Info, release func(), err error) {
	release = func() {}
	name, variant, err := ResolveVariant(pkg, format, opts.Variant)
	if err != nil {
		return nil, func() {}, err
	}
	f := pkg.Formats[format] // present: ResolveVariant checked it
	contents, err := buildContents(opts.Binary, opts.PluginsDir, variant.Plugin)
	if err != nil {
		return nil, func() {}, err
	}
	if opts.SystemConfig != "" && systemdFormats[format] {
		sys, err := systemConfigContent(opts.SystemConfig)
		if err != nil {
			return nil, func() {}, err
		}
		contents = append(contents, sys)
	}
	// Depends = what core itself needs in this package format (`depend`) ∪ the OS
	// packages declared by every plugin the variant ships (`plugin`) or needs
	// without shipping (`depend`) (D-CANDY-6) — never a transcribed per-plugin list.
	pluginDeps, err := PluginDepends(opts.PluginsDir, unionNames(variant.Plugin, variant.Depend), format, opts.OS)
	if err != nil {
		return nil, func() {}, err
	}
	depends := unionNames(pkg.Depend[deploykit.PackageFormatForNFPM(format)], pluginDeps)
	// The systemd units + the system-wide config ship ONLY in the
	// systemd-capable formats (deb/rpm/archlinux). msix (Windows) has no
	// systemd — skipped.
	if systemdFormats[format] {
		extra, cleanup, err := systemdContents(pkg)
		if err != nil {
			return nil, func() {}, err
		}
		release = cleanup
		contents = append(contents, extra...)
	}
	arch := ArchMap(format, opts.Arch)

	// The variant family (`charly`, `charly-full`, `charly-minimal`, …) is a set of
	// MUTUALLY-EXCLUSIVE packages over a SHARED file set: every variant installs the
	// identical binary + plugin paths (buildContents), so pacman/dpkg/rpm refuse to
	// overwrite one variant with another unless the packages declare it. Derive the
	// family from (name, variants) and declare the relationships the canonical Arch
	// family pattern actually uses (nvidia / nvidia-dkms / nvidia-open):
	//   - Provides the BASE name on every variant, so `Depends: charly` is satisfied
	//     by whichever variant is installed;
	//   - Conflicts every OTHER family member, so two variants can never co-install
	//     over the shared paths.
	// NO Replaces, and that is load-bearing. The canonical pattern's replace is a
	// VERSION-BOUNDED migration one (`nvidia-open` declares `replaces: nvidia<=580.119.02-2`),
	// not an unconditional mutual one: an upgrade asks, for each INSTALLED member,
	// which packages declare `Replaces` on it, and it must find at most one. Declaring
	// every variant a replacer of every other gives each installed member TWO
	// candidates, so a routine `pacman -Syu` — not an explicit swap — dies inside the
	// transaction:
	//     :: Replace charly with charly/charly-full? [Y/n]
	//     :: Replace charly with charly/charly-minimal? [Y/n]
	//     error: unresolvable package conflicts detected
	//     :: charly-full-<ver> and charly-minimal-<ver> are in conflict
	// measured when a consumer image installed `charly` and a later build step
	// upgraded (opencharly/charly-arch#13). A SWAP stays supported and explicit: the
	// Conflicts entry makes `pacman -S <other-variant>` prompt to remove the installed
	// one, and remove-then-install works unconditionally. The consequence — a variant
	// keeps its flavour across upgrades instead of being silently swapped for the
	// default — is the point of a flavour: `charly-minimal` exists to ship fewer
	// plugins, and an upgrade must not quietly undo that choice.
	// msix (Windows) has no package-relationship concept and ignores these.
	var conflicts []string
	for _, fam := range pkg.PackageNames() {
		if fam != name {
			conflicts = append(conflicts, fam)
		}
	}

	info = &nfpm.Info{
		Overridables: nfpm.Overridables{
			Depends:    depends,
			Recommends: f.Recommends,
			Suggests:   f.Suggests,
			Provides:   []string{pkg.Name},
			Conflicts:  conflicts,
			Contents:   contents,
		},
		Name:    name,
		Arch:    arch,
		Version: opts.Version,
		// The version as written: nfpm's default schema parses it as semver and drops
		// the leading zeros a CalVer's time of day carries.
		VersionSchema: "none",
		Release:       opts.Release,
		Description:   pkg.Description,
		Maintainer:    pkg.Maintainer,
		Homepage:      pkg.Homepage,
		License:       pkg.License,
		Section:       pkg.Section,
		Priority:      pkg.Priority,
	}

	// Per-format arch + signing.
	switch format {
	case "deb":
		info.Deb.Arch = arch
		if opts.SigningKey != "" {
			info.Deb.Signature.KeyFile = opts.SigningKey
		}
	case "rpm":
		info.RPM.Arch = arch
		if opts.SigningKey != "" {
			info.RPM.Signature.KeyFile = opts.SigningKey
		}
	case "archlinux":
		info.ArchLinux.Arch = arch
	case "msix":
		info.MSIX.Arch = arch
		info.MSIX.Publisher = f.Publisher
		info.MSIX.Properties.DisplayName = pkg.Name
		info.MSIX.Properties.PublisherDisplayName = pkg.Name
		info.MSIX.Properties.Logo = opts.MSIXLogo
		info.MSIX.Applications = []nfpm.MSIXApplication{{
			ID:         pkg.Name,
			Executable: "charly.exe",
			VisualElements: nfpm.MSIXVisualElements{
				DisplayName: pkg.Name,
				Description: pkg.Description,
			},
		}}
		if opts.MSIXPFX != "" {
			info.MSIX.Signature.PFXFile = opts.MSIXPFX
		}
	}

	return info, release, nil
}

// systemdFormats are the nFPM formats that ship the systemd units + the
// system-wide config. msix has no systemd — excluded.
var systemdFormats = map[string]bool{"deb": true, "rpm": true, "archlinux": true}

// systemdContents renders the packaging section's systemd units + preset files
// into nfpm contents (nil when the packaging section declares none). The
// system configuration the package installs at /etc/charly/charly.yml is a
// separate input, BuildOptions.SystemConfig, shipped by systemConfigContent.
func systemdContents(pkg *spec.Packaging) (files.Contents, func(), error) {
	return systemdUnitContents(pkg)
}

// buildContents assembles the package contents for the SHARED-HOST plugin
// layout (opencharly/sdk#256): the shared `charly-lib` multi-call host ships
// ONCE at /usr/lib/charly/plugins/charly-lib, and every variant plugin is a
// `plugin-<word>` SYMLINK to it. A plugin entry that is a regular file is a
// hard error — the per-plugin-binary layout (one re-linked copy of the shared
// SDK/spec closure per plugin) is retired, never silently shipped.
func buildContents(binary, pluginsDir string, plugins []string) (files.Contents, error) {
	if _, err := os.Stat(binary); err != nil {
		return nil, fmt.Errorf("binary %s: %w", binary, err)
	}
	contents := files.Contents{
		{
			Source:      binary,
			Destination: "/usr/bin/charly",
			FileInfo: &files.ContentFileInfo{
				Mode: 0o755,
			},
		},
	}
	host := filepath.Join(pluginsDir, sharedHostName)
	if len(plugins) > 0 && !fileExists(host) {
		return nil, fmt.Errorf("plugins dir %s has no %s shared host; the packaging requires the shared-host layout (plugin-<word> symlinks -> %s)", pluginsDir, sharedHostName, sharedHostName)
	}
	if fileExists(host) {
		contents = append(contents, &files.Content{
			Source:      host,
			Destination: filepath.Join("/usr/lib/charly/plugins/", sharedHostName),
			FileInfo:    &files.ContentFileInfo{Mode: 0o755},
		})
	}
	for _, p := range plugins {
		// DESIGN D-PLUG-4: a variant names a plugin by its WORD; the installed file is plugin-<word>
		file := pluginFileName(p)
		bin := filepath.Join(pluginsDir, file)
		fi, err := os.Lstat(bin)
		if err != nil {
			return nil, fmt.Errorf("variant plugin %q: %s: %w", p, bin, err)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			return nil, fmt.Errorf("variant plugin %q (%s) is a regular file; the packaging requires a plugin-<word> symlink to %s (the per-plugin binary layout is retired)", p, bin, sharedHostName)
		}
		target, err := os.Readlink(bin)
		if err != nil {
			return nil, fmt.Errorf("variant plugin %q: readlink %s: %w", p, bin, err)
		}
		if filepath.Base(target) != sharedHostName {
			return nil, fmt.Errorf("variant plugin %q (%s) links to %q, want %s", p, bin, target, sharedHostName)
		}
		contents = append(contents, &files.Content{
			Source:      target,
			Destination: filepath.Join("/usr/lib/charly/plugins/", file),
			Type:        files.TypeSymlink,
		})
		prov := bin + ".providers"
		if _, err := os.Stat(prov); err == nil {
			contents = append(contents, &files.Content{
				Source:      prov,
				Destination: filepath.Join("/usr/lib/charly/plugins/", file+".providers"),
				FileInfo:    &files.ContentFileInfo{Mode: 0o644},
			})
		}
	}
	return contents, nil
}

// pluginFileName is the installed file of a plugin's word (D-PLUG-1: the repository, and so the
// binary and its candy, are `plugin-<word>`). A packaging variant names the word (D-PLUG-4).
func pluginFileName(word string) string { return "plugin-" + word }

// sharedHostName is the filename of the shared multi-call plugin host the
// packaging ships once (opencharly/sdk#256).
const sharedHostName = "charly-lib"

// fileExists reports whether path exists (any file type).
func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// unionNames returns a ∪ b in first-seen order without duplicates; nil when both are empty.
func unionNames(a, b []string) []string {
	var out []string
	seen := make(map[string]bool, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, n := range list {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// systemConfigPath is where the package installs the system configuration the loader reads as its
// system layer (loaderkit's config stack).
const systemConfigPath = "/etc/charly/charly.yml"

// systemConfigContent ships the generated system configuration at /etc/charly/charly.yml. It is a
// config file the host owns after install, so an upgrade never overwrites an edit (`noreplace`).
func systemConfigContent(src string) (*files.Content, error) {
	if _, err := os.Stat(src); err != nil {
		return nil, fmt.Errorf("system config %s: %w", src, err)
	}
	return &files.Content{
		Source:      src,
		Destination: systemConfigPath,
		Type:        files.TypeConfigNoReplace,
		FileInfo:    &files.ContentFileInfo{Mode: 0o644},
	}, nil
}
