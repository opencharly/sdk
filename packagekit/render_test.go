package packagekit

// render_test.go — the packaging section's systemd units + system-wide config
// render into the deb/rpm/archlinux package contents (NOT msix — no systemd),
// and the non-autostarting contract holds (units ship with [Install] but no
// post-install enable; the preset files disable them).

import (
	"strings"
	"testing"

	"github.com/goreleaser/nfpm/v2"
	"github.com/opencharly/spec/spec"
)

// testPackagingWithSystemd returns the fixture packaging section plus a
// systemd + config declaration.
func testPackagingWithSystemd() *spec.Packaging {
	pkg := testPackaging()
	pkg.Systemd = []*spec.PackagingSystemdUnit{
		{
			Name:              "charly-mcp",
			Scope:             "system",
			Exec:              "/usr/bin/charly mcp serve --listen 127.0.0.1:18765",
			Description:       "Charly MCP server (Streamable HTTP on 127.0.0.1:18765)",
			Restart:           "on-failure",
			After:             []string{"network-online.target"},
			Wants:             []string{"network-online.target"},
			Working_directory: "/etc/charly",
		},
		{
			Name:        "charly-mcp",
			Scope:       "user",
			Exec:        "/usr/bin/charly mcp serve --listen 127.0.0.1:18765",
			Description: "Charly MCP server (user session, Streamable HTTP on 127.0.0.1:18765)",
			Restart:     "on-failure",
		},
	}
	return pkg
}

// TestBuildInfoSystemdContents — the deb/rpm/archlinux contents carry the
// systemd units + presets + the system-wide config; msix does not.
func TestBuildInfoSystemdContents(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackagingWithSystemd()

	for _, format := range []string{"deb", "rpm", "archlinux"} {
		opts := BuildOptions{Binary: binary, PluginsDir: pluginsDir, Version: "2026.250.0001", Arch: "amd64", Variant: "minimal"}
		info, release, err := BuildInfo(pkg, format, opts)
		t.Cleanup(release)
		if err != nil {
			t.Fatalf("BuildInfo(%s): %v", format, err)
		}
		dests := contentsDestinations(info)
		for _, want := range []string{
			"/usr/lib/systemd/system/charly-mcp.service",
			"/usr/lib/systemd/user/charly-mcp.service",
			"/usr/lib/systemd/system-preset/50-charly.preset",
			"/usr/lib/systemd/user-preset/50-charly.preset",
			"/etc/charly",
		} {
			if !dests[want] {
				t.Errorf("%s: missing %s (contents: %v)", format, want, keysOf(dests))
			}
		}
		// The unit's working_directory ships as a DIRECTORY the package owns: systemd
		// refuses to start a unit whose WorkingDirectory does not exist (CHDIR).
		for _, c := range info.Contents {
			if c.Destination == "/etc/charly" && c.Type != "dir" {
				t.Errorf("%s: /etc/charly ships as %q, want a dir entry", format, c.Type)
			}
		}
	}

	for _, format := range []string{"msix"} {
		opts := BuildOptions{Binary: binary, PluginsDir: pluginsDir, Version: "2026.250.0001", Arch: "amd64", Variant: "minimal"}
		info, release, err := BuildInfo(pkg, format, opts)
		t.Cleanup(release)
		if err != nil {
			t.Fatalf("BuildInfo(%s): %v", format, err)
		}
		for _, c := range info.Contents {
			if strings.Contains(c.Destination, "systemd") || strings.Contains(c.Destination, "/etc/charly/") {
				t.Errorf("%s: must NOT ship %s (no systemd)", format, c.Destination)
			}
		}
	}
}

// TestRenderSystemdUnit_NonAutostarting — the rendered unit carries [Install]
// (so `systemctl enable` works when the operator opts in) but the renderer
// emits no enable — the non-autostarting contract; the preset disables it.
func TestRenderSystemdUnit_NonAutostarting(t *testing.T) {
	u := &spec.PackagingSystemdUnit{
		Name:        "charly-mcp",
		Scope:       "system",
		Exec:        "/usr/bin/charly mcp serve --listen 127.0.0.1:18765",
		Description: "test",
	}
	rendered := renderSystemdUnit(u, "multi-user.target")
	for _, want := range []string{"[Unit]", "ExecStart=", "[Install]", "WantedBy=multi-user.target", "Restart=on-failure"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered unit lacks %q: %s", want, rendered)
		}
	}
	if strings.Contains(rendered, "[Unit]\nExecStart") && !strings.Contains(rendered, "Type=simple") {
		t.Errorf("rendered unit lacks Type=simple: %s", rendered)
	}
	preset := renderPreset([]string{"charly-mcp.service"})
	if !strings.Contains(preset, "disable charly-mcp.service") {
		t.Errorf("preset must disable the unit: %s", preset)
	}
}

// contentsDestinations returns the set of content destinations.
func contentsDestinations(info *nfpm.Info) map[string]bool {
	out := make(map[string]bool)
	for _, c := range info.Contents {
		out[c.Destination] = true
	}
	return out
}

// keysOf returns the keys of a map, joined for a failure message.
func keysOf(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return strings.Join(keys, ", ")
}

// A unit's working_directory is a path the package owns, so it is absolute; a relative one is
// rejected with an error that names it.
func TestBuildInfoRejectsARelativeWorkingDirectory(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackagingWithSystemd()
	pkg.Systemd[0].Working_directory = "etc/charly"
	opts := BuildOptions{Binary: binary, PluginsDir: pluginsDir, Version: "2026.250.0001", Arch: "amd64", Variant: "minimal"}
	_, release, err := BuildInfo(pkg, "archlinux", opts)
	t.Cleanup(release)
	if err == nil || !strings.Contains(err.Error(), `working_directory "etc/charly": must be an absolute path`) {
		t.Fatalf("BuildInfo with a relative working_directory: err = %v, want the naming error", err)
	}
}

// Two units that share one working_directory ship it as exactly one dir entry.
func TestBuildInfoShipsASharedWorkingDirectoryOnce(t *testing.T) {
	binary, pluginsDir := fixtureInputs(t)
	pkg := testPackagingWithSystemd()
	pkg.Systemd[1].Working_directory = "/etc/charly"
	opts := BuildOptions{Binary: binary, PluginsDir: pluginsDir, Version: "2026.250.0001", Arch: "amd64", Variant: "minimal"}
	info, release, err := BuildInfo(pkg, "archlinux", opts)
	t.Cleanup(release)
	if err != nil {
		t.Fatalf("BuildInfo: %v", err)
	}
	n := 0
	for _, c := range info.Contents {
		if c.Destination == "/etc/charly" {
			n++
			if c.Type != "dir" {
				t.Errorf("/etc/charly ships as %q, want a dir entry", c.Type)
			}
		}
	}
	if n != 1 {
		t.Fatalf("/etc/charly has %d content entries, want exactly 1", n)
	}
}
