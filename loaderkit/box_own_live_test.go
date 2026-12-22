package loaderkit

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
)

// TestABoxBuildsItsOwnStepLast builds a box and a box that starts from it with podman. Each has a
// `run:` step of its own, which runs after the steps of the candies it requires (DESIGN D-CANDY-2).
func TestABoxBuildsItsOwnStepLast(t *testing.T) {
	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("podman is not installed")
	}
	tag := strings.ToLower(rand.Text())
	source := "localhost/own-source:" + tag
	names := []string{"web", "docs"}
	t.Cleanup(func() {
		for _, n := range []string{"localhost/docs:" + tag, "localhost/web:" + tag, source} {
			_ = exec.Command("podman", "rmi", "-f", n).Run()
		}
	})
	dir := t.TempDir()
	build := func(image, containerfile string) (string, bool) {
		file := filepath.Join(dir, "Containerfile")
		if err := os.WriteFile(file, []byte(containerfile), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("podman", "build", "-t", image, "-f", file, dir).CombinedOutput()
		return string(out), err == nil
	}
	if out, ok := build(source, "FROM docker.io/library/alpine:3.22\nRUN apk add -q curl tar\nRUN sh <<'EOF'\ntrue\nEOF\n"); !ok {
		t.Skipf("this podman cannot build the test's source image, which needs the network and here-document steps: %s", out)
	}
	line := func(word string) []spec.Step {
		return []spec.Step{{Run: word, Command: "echo " + word + " >> /order", Guard: &spec.Guard{Unless: "grep -q " + word + " /order"}}}
	}
	uf := &spec.UnifiedFile{
		Default: &spec.DocumentDefault{ImageRegistry: "localhost"},
		Box: spec.BoxMap{
			"web":  spec.EncodeBox(spec.BoxConfig{From: "source-image", Require: []spec.CandyRef{"zeta", "alpha"}, Step: line("own-of-web")}),
			"docs": spec.EncodeBox(spec.BoxConfig{From: "web", Require: []spec.CandyRef{"tools"}, Step: line("own-of-docs")}),
		},
		Candy: map[string]json.RawMessage{},
		PluginKinds: map[string]map[string]json.RawMessage{
			"source": {"source-image": json.RawMessage(`{"description":"The source","oci":"` + source + `","os":"fedora"}`)},
			"os":     {"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","init":{"container":"supervisord","system":"systemd"}}`)},
		},
	}
	for _, n := range []string{"alpha", "zeta", "tools"} {
		uf.Candy[n] = spec.EncodeInlineCandy(&spec.InlineCandy{CandyYAML: spec.CandyYAML{Name: n, Description: n, Step: line(n)}})
	}
	scanned, err := ProjectCandiesScanned(uf, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := uf.ProjectConfig()
	g := deploykit.NewRenderGenerator()
	g.Dir, g.BuildDir = dir, filepath.Join(dir, ".build")
	g.Containerfiles = map[string]string{}
	g.Candies = FinalizeScannedCandies(scanned, nil)
	g.EmitBakedPlugins = func(*strings.Builder, string, []string) error { return nil }
	g.ValidateTextEgress = func(string, string) error { return nil }
	g.CollectBoxEndpoints = func(string) (map[string]spec.Endpoint, error) { return nil, nil }
	g.CollectBoxVolume = func(string, string) ([]deploykit.VolumeMount, error) { return nil, nil }
	g.Boxes = map[string]*buildkit.ResolvedBox{}
	for _, n := range names {
		img, err := buildkit.ResolveBox(cfg, n, tag, dir, buildkit.ResolveOpts{})
		if err != nil {
			t.Fatal(err)
		}
		img.BakedMetadata = &spec.BakedLabelSet{}
		g.Boxes[n] = img
	}
	order, err := deploykit.GlobalCandyOrder(g.Boxes, g.Candies)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		img := g.Boxes[n]
		for _, c := range order {
			for _, own := range img.Candy {
				if c == own {
					img.RenderCandyOrder = append(img.RenderCandyOrder, c)
				}
			}
		}
	}
	if err := g.Generate(names); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"web": "zeta alpha own-of-web", "docs": "zeta alpha own-of-web tools own-of-docs"}
	for _, n := range names {
		image := "localhost/" + n + ":" + tag
		if out, ok := build(image, g.Containerfiles[n]); !ok {
			t.Fatalf("build %s: %s", n, out)
		}
		out, err := exec.Command("podman", "run", "--rm", image, "cat", "/order").CombinedOutput()
		if got := strings.Join(strings.Fields(string(out)), " "); err != nil || got != want[n] {
			t.Errorf("%s was built in the order %q (%v), want %q", n, got, err, want[n])
		}
	}
}
