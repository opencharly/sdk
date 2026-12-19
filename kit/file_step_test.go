package kit

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/spec"
)

func runScript(t *testing.T, script string) (string, error) {
	t.Helper()
	out, err := exec.Command("sh", "-c", "set -e\n"+script).CombinedOutput()
	return string(out), err
}

// TestRenderFileScript runs each effect's script against a real directory (D-IR-4).
func TestRenderFileScript(t *testing.T) {
	work := t.TempDir()
	source := filepath.Join(work, "tool")
	if err := os.WriteFile(source, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("payload"))
	digest := "sha256:" + hex.EncodeToString(sum[:])
	download := func(sha string) *spec.Download {
		return &spec.Download{Url: spec.Url("file://" + source), Sha256: spec.Sha256(sha)}
	}
	apply := func(dest string, entry spec.File) (string, error) {
		script, err := RenderFileScript(dest, entry)
		if err != nil {
			t.Fatal(err)
		}
		return runScript(t, script)
	}

	if out, err := apply(filepath.Join(work, "dir"), spec.File{Dir: true, Mode: "0700"}); err != nil {
		t.Fatalf("dir: %v\n%s", err, out)
	}
	if info, err := os.Stat(filepath.Join(work, "dir")); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("dir: %v %v", info, err)
	}
	link := filepath.Join(work, "bin", "link")
	if out, err := apply(link, spec.File{Link: source}); err != nil {
		t.Fatalf("link: %v\n%s", err, out)
	}
	if got, err := os.Readlink(link); err != nil || got != source {
		t.Fatalf("link: %q %v", got, err)
	}
	got := filepath.Join(work, "got")
	if out, err := apply(got, spec.File{Download: download(digest), Mode: "0755"}); err != nil {
		t.Fatalf("download: %v\n%s", err, out)
	}
	if data, _ := os.ReadFile(got); string(data) != "payload" {
		t.Fatalf("download wrote %q", data)
	}
	// An unpinned-for-this-content download fails and places nothing.
	bad := filepath.Join(work, "bad")
	if _, err := apply(bad, spec.File{Download: download("sha256:" + strings.Repeat("0", 64))}); err == nil {
		t.Fatal("download accepted bytes that do not match sha256")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("a refused download left its destination")
	}
	if _, err := RenderFileScript("/x", spec.File{Extract: download(digest)}); err == nil {
		t.Fatal("extract accepted a source that is no archive")
	}
}

// TestRenderRunCommandGuards runs a run step's command under each guard (D-IR-2).
func TestRenderRunCommandGuards(t *testing.T) {
	for name, c := range map[string]struct {
		guard *spec.Guard
		runs  bool
	}{
		"no guard":       {nil, true},
		"creates absent": {&spec.Guard{Creates: "/nonexistent-path"}, true},
		"creates exists": {&spec.Guard{Creates: "/"}, false},
		"unless fails":   {&spec.Guard{Unless: "false"}, true},
		"unless holds":   {&spec.Guard{Unless: "true"}, false},
	} {
		out, err := runScript(t, stepkit.RenderRunCommand(&spec.Step{Command: "echo ran-$X", Guard: c.guard}, "", map[string]string{"X": "1"}))
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if got := strings.Contains(out, "ran-1"); got != c.runs {
			t.Errorf("%s: ran = %v, want %v\n%s", name, got, c.runs, out)
		}
	}
}
