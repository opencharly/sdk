package deploykit

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// TestABoxRunsAsTheAccountOfItsBase builds boxes that start from one another with podman and reads
// from the images who they run as (DESIGN D-DEF-2, D-IR-8). A box that writes no account runs as its
// base's, and one that writes its own runs as that.
func TestABoxRunsAsTheAccountOfItsBase(t *testing.T) {
	ctx := context.Background()
	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("podman is not installed")
	}
	tag := strings.ToLower(rand.Text())
	source := "localhost/account-source:" + tag
	names := []string{"base", "plain", "same", "own"}
	t.Cleanup(func() {
		for _, n := range []string{"own", "same", "plain", "base"} {
			_ = exec.Command("podman", "rmi", "-f", "localhost/"+n+":"+tag).Run()
		}
		_ = exec.Command("podman", "rmi", "-f", source).Run()
	})
	dir := t.TempDir()
	build := func(image, containerfile string) (string, bool) {
		file := filepath.Join(dir, "Containerfile")
		if err := os.WriteFile(file, []byte(containerfile), 0o600); err != nil {
			t.Fatal(err)
		}
		out, exit, stderr := hostRun(t, ctx, "podman", "build", "-t", image, "-f", file, dir)
		return out + stderr, exit == 0
	}
	const sourceFile = "FROM docker.io/library/alpine:3.22\nRUN apk add -q curl tar\nRUN sh <<'EOF'\ntrue\nEOF\n"
	if out, ok := build(source, sourceFile); !ok {
		t.Skipf("this podman cannot build the test's source image, which needs the network and here-document steps: %s", out)
	}

	uid, gid := 1234, 1234
	cfg := &spec.Config{
		Default: &spec.DocumentDefault{ImageRegistry: "localhost"},
		Box: spec.BoxMap{
			"base":  spec.EncodeBox(spec.BoxConfig{From: "source-image", User: "app", UID: &uid, GID: &gid}),
			"plain": spec.EncodeBox(spec.BoxConfig{From: "base"}),
			"same":  spec.EncodeBox(spec.BoxConfig{From: "plain", User: "app"}),
			"own":   spec.EncodeBox(spec.BoxConfig{From: "plain", User: "dev"}),
		},
		PluginKinds: map[string]map[string]json.RawMessage{
			"source": {"source-image": json.RawMessage(`{"description":"The source","oci":"` + source + `","os":"fedora"}`)},
			"os":     {"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","init":{"container":"supervisord","system":"systemd"}}`)},
		},
	}
	if err := os.MkdirAll(filepath.Join(dir, "candy", "probe"), 0o755); err != nil {
		t.Fatal(err)
	}
	step := []spec.Step{{Run: "a file of the user", Command: `touch "$HOME/$(id -un)"`, Scope: "user"}}
	g := NewRenderGenerator()
	g.Dir, g.BuildDir = dir, filepath.Join(dir, ".build")
	g.Containerfiles = map[string]string{}
	g.Boxes = map[string]*buildkit.ResolvedBox{}
	g.Candies = map[string]CandyModel{"probe": testCandy("probe", spec.CandyModel{Step: step, RunOps: step}, spec.CandyView{})}
	g.EmitBakedPlugins = func(*strings.Builder, string, []string) error { return nil }
	g.ValidateTextEgress = func(string, string) error { return nil }
	g.CollectBoxEndpoints = func(string) (map[string]spec.Endpoint, error) { return nil, nil }
	g.CollectBoxVolume = func(string, string) ([]VolumeMount, error) { return nil, nil }
	for _, n := range names {
		img, err := buildkit.ResolveBox(cfg, n, tag, dir, buildkit.ResolveOpts{})
		if err != nil {
			t.Fatal(err)
		}
		img.RenderCandyOrder = []string{"probe"}
		img.BakedMetadata = &spec.BakedLabelSet{}
		g.Boxes[n] = img
	}
	if err := g.Generate(names); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"base":  "app 1234 /home/app app",
		"plain": "app 1234 /home/app app",
		"same":  "app 1234 /home/app app",
		"own":   "dev 1000 /home/dev dev",
	}
	for _, n := range names {
		image := "localhost/" + n + ":" + tag
		if out, ok := build(image, g.Containerfiles[n]); !ok {
			t.Fatalf("build %s: %s", n, out)
		}
		// Who runs, with which uid, in which directory, and who owns the file the user's step wrote.
		out, exit, stderr := hostRun(t, ctx, "podman", "run", "--rm", image, "sh", "-c",
			`echo "$(id -un) $(id -u) $(pwd) $(stat -c %U "$(pwd)/$(id -un)")"`)
		if got := strings.TrimSpace(out); exit != 0 || got != want[n] {
			t.Errorf("%s runs as %q (exit %d %s), want %q", n, got, exit, stderr, want[n])
		}
	}
}
