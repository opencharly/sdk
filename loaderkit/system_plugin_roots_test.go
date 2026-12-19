package loaderkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystemPlugins(t *testing.T) {
	for _, c := range []struct {
		name, content, want, err string
		writeEmpty               bool
	}{
		{name: "absent"},
		{name: "present zero-byte file", writeEmpty: true},
		{name: "no plugin directive", content: "import: {}\n"},
		{name: "empty directive", content: "plugin: {}\n"},
		{name: "ordinary ref", content: "plugin:\n  box: {repo: opencharly/plugin-box, release: v2026.276.1100}\n", want: "v2026.276.1100"},
		{name: "missing release", content: "plugin:\n  box: {repo: opencharly/plugin-box}\n", err: "release"},
		{name: "wrong word", content: "plugin:\n  box: {repo: opencharly/plugin-check, release: v2026.276.1100}\n", err: "repo"},
		{name: "string shorthand", content: "plugin: {box: box}\n", err: "box"},
		{name: "unreadable as file", err: "directory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "charly.yml")
			t.Setenv(SystemConfigEnv, path)
			if c.name == "unreadable as file" {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if c.writeEmpty || c.content != "" {
				if err := os.WriteFile(path, []byte(c.content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			roots, err := SystemPlugins()
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) || !strings.Contains(err.Error(), path) {
					t.Fatalf("want %q at system path, got %v", c.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := string(roots["box"].Release); got != c.want {
				t.Fatalf("box release = %q; want %q", got, c.want)
			}
			if c.want == "" && (roots == nil || len(roots) != 0) {
				t.Fatalf("want empty map, got %#v", roots)
			}
		})
	}
}
