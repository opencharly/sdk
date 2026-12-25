package deploykit

// dev_plugins.go — the welded plugins of a check bed's in-development charly package, built
// locally from the packaging project's own pins.
//
// A native charly package ships the shared `charly-lib` host at /usr/lib/charly/plugins with one
// `plugin-<word>` symlink per welded plugin (the shared-host layout of `release-package`). A release build
// produces that directory in opencharly/charly-lib's workflow; a check bed installs the build under
// test (DESIGN D-CHK-4) and never pulls a published artifact, so it produces the same directory
// here: clone each pinned plugin at its tag, generate the host with charlylib/hostgen, build it,
// lay out the symlinks, and write each plugin's `.providers` manifest and its own candy beside it.
// The result is cached by the pins, so a bed rebuilds it only when the pins change.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/opencharly/sdk/charlylib/hostgen"
	"github.com/opencharly/sdk/storekit"
)

// weldedPinsFile is the packaging project's list of welded plugins, `<name>@<tag>` per line
// (opencharly/charly's scripts/host-command-plugins.txt).
const weldedPinsFile = "scripts/host-command-plugins.txt"

// sharedHostBinary is the shared multi-call host every welded plugin symlinks to.
const sharedHostBinary = "charly-lib"

// devPluginsCommand runs one build command; a package var so a test drives the layout without
// cloning or compiling.
var devPluginsCommand = func(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// devPluginsProviders writes one plugin's `.providers` manifest from its candy directory with the
// in-development binary (`charly __plugin-providers`); a package var for the same reason.
var devPluginsProviders = func(ctx context.Context, binary, candyDir string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, binary, "__plugin-providers", candyDir).Output()
	if err != nil {
		return nil, fmt.Errorf("%s __plugin-providers %s: %w", binary, candyDir, err)
	}
	return out, nil
}

// devPluginsRoot is where the built directories are kept, one per pin set.
var devPluginsRoot = func() (string, error) { return storekit.CacheSubdir("dev-plugins") }

// localDevPluginsDir returns the shared-host plugins directory for the welded pins of
// projectDir, building it on first use. binary is the in-development charly that writes the
// `.providers` manifests.
func localDevPluginsDir(ctx context.Context, binary, projectDir string) (string, error) {
	pinsPath := filepath.Join(projectDir, weldedPinsFile)
	pinsData, err := os.ReadFile(pinsPath)
	if err != nil {
		return "", fmt.Errorf("dev-local-pkg: the packaging project's welded plugin pins: %w", err)
	}
	root, err := devPluginsRoot()
	if err != nil {
		return "", fmt.Errorf("dev-local-pkg: dev plugins store: %w", err)
	}
	sum := sha256.Sum256(pinsData)
	dir := filepath.Join(root, hex.EncodeToString(sum[:8]))
	if hasSharedHost(dir) {
		return dir, nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("dev-local-pkg: %w", err)
	}
	work, err := os.MkdirTemp(root, "build-")
	if err != nil {
		return "", fmt.Errorf("dev-local-pkg: %w", err)
	}
	defer func() { _ = os.RemoveAll(work) }()
	out := filepath.Join(work, "plugins")
	if err := buildDevPlugins(ctx, binary, pinsPath, work, out); err != nil {
		return "", err
	}
	if err := os.Rename(out, dir); err != nil && !hasSharedHost(dir) {
		return "", fmt.Errorf("dev-local-pkg: publish %s: %w", dir, err)
	}
	return dir, nil
}

// buildDevPlugins clones the pinned plugins into work, builds the shared host, and lays out out.
func buildDevPlugins(ctx context.Context, binary, pinsPath, work, out string) error {
	src := filepath.Join(work, "src")
	host := filepath.Join(work, "host")
	pins, err := hostgen.ParsePins(pinsPath)
	if err != nil {
		return fmt.Errorf("dev-local-pkg: %w", err)
	}
	for _, p := range pins {
		if err := fetchPluginAtTag(ctx, work, filepath.Join(src, p.Name), p); err != nil {
			return err
		}
	}
	sdkVersion, err := pinnedSDKVersion(src, pins)
	if err != nil {
		return err
	}
	files, _, err := hostgen.Generate(pinsPath, "github.com/opencharly/charly-lib", sdkVersion, hostgen.DefaultGoVersion)
	if err != nil {
		return fmt.Errorf("dev-local-pkg: %w", err)
	}
	if err := os.MkdirAll(host, 0o755); err != nil {
		return fmt.Errorf("dev-local-pkg: %w", err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(host, name), data, 0o644); err != nil {
			return fmt.Errorf("dev-local-pkg: %w", err)
		}
	}
	goEnv := []string{"GOWORK=off", "CGO_ENABLED=0", "GOFLAGS=-mod=mod"}
	for _, p := range pins {
		if err := devPluginsCommand(ctx, host, goEnv, "go", "mod", "edit", "-replace", p.Module+"="+pluginCandyDir(src, p)); err != nil {
			return fmt.Errorf("dev-local-pkg: %w", err)
		}
	}
	if err := devPluginsCommand(ctx, host, goEnv, "go", "mod", "tidy"); err != nil {
		return fmt.Errorf("dev-local-pkg: %w", err)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return fmt.Errorf("dev-local-pkg: %w", err)
	}
	if err := devPluginsCommand(ctx, host, goEnv, "go", "build", "-buildvcs=false", "-trimpath", "-ldflags", "-s -w", "-o", filepath.Join(out, sharedHostBinary), "."); err != nil {
		return fmt.Errorf("dev-local-pkg: build the shared host: %w", err)
	}
	return layOutDevPlugins(ctx, binary, src, out, pins)
}

// layOutDevPlugins writes the shared-host layout `release-package` packages: a `plugin-<word>`
// symlink to the host, its `.providers` manifest, and its own candy as `<plugin>.candy.yml`.
func layOutDevPlugins(ctx context.Context, binary, src, out string, pins []hostgen.Pin) error {
	for _, p := range pins {
		if err := os.Symlink(sharedHostBinary, filepath.Join(out, p.Name)); err != nil {
			return fmt.Errorf("dev-local-pkg: %w", err)
		}
		dir := pluginCandyDir(src, p)
		prov, err := devPluginsProviders(ctx, binary, dir)
		if err != nil {
			return fmt.Errorf("dev-local-pkg: %w", err)
		}
		if err := os.WriteFile(filepath.Join(out, p.Name+".providers"), prov, 0o644); err != nil {
			return fmt.Errorf("dev-local-pkg: %w", err)
		}
		candy, err := os.ReadFile(filepath.Join(dir, "charly.yml"))
		if err != nil {
			return fmt.Errorf("dev-local-pkg: %s's candy: %w", p.Name, err)
		}
		if err := os.WriteFile(filepath.Join(out, p.Name+".candy.yml"), candy, 0o644); err != nil {
			return fmt.Errorf("dev-local-pkg: %w", err)
		}
	}
	return nil
}

// fetchPluginAtTag checks a pinned plugin out at its tag into dest. It fetches the tag by ref and
// checks out FETCH_HEAD: cloning with --branch warns "is not a commit!" for an annotated tag,
// which a bed's zero-warnings gate would rightly count.
func fetchPluginAtTag(ctx context.Context, work, dest string, p hostgen.Pin) error {
	url := "https://github.com/opencharly/" + p.Name + ".git"
	steps := [][]string{
		{"init", "--quiet", dest},
		{"-C", dest, "fetch", "--quiet", "--depth", "1", url, "refs/tags/" + p.Tag},
		{"-C", dest, "-c", "advice.detachedHead=false", "checkout", "--quiet", "FETCH_HEAD"},
	}
	for _, args := range steps {
		if err := devPluginsCommand(ctx, work, nil, "git", args...); err != nil {
			return fmt.Errorf("dev-local-pkg: fetch %s@%s: %w", p.Name, p.Tag, err)
		}
	}
	return nil
}

// pluginCandyDir is a cloned plugin's candy directory (its Go module).
func pluginCandyDir(src string, p hostgen.Pin) string {
	return filepath.Join(src, p.Name, "candy", p.Name)
}

// pinnedSDKVersion is the highest github.com/opencharly/sdk version the pinned plugins require —
// the version the shared host links, as Go's minimal version selection would pick it.
func pinnedSDKVersion(src string, pins []hostgen.Pin) (string, error) {
	best := ""
	for _, p := range pins {
		data, err := os.ReadFile(filepath.Join(pluginCandyDir(src, p), "go.mod"))
		if err != nil {
			return "", fmt.Errorf("dev-local-pkg: %s's go.mod: %w", p.Name, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
			if len(f) >= 2 && f[0] == "github.com/opencharly/sdk" && (best == "" || semver.Compare(best, f[1]) < 0) {
				best = f[1]
			}
		}
	}
	if best == "" {
		return "", fmt.Errorf("dev-local-pkg: no pinned plugin requires github.com/opencharly/sdk")
	}
	return best, nil
}

// hasSharedHost reports whether dir holds a built shared host.
func hasSharedHost(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, sharedHostBinary))
	return err == nil && !fi.IsDir()
}
