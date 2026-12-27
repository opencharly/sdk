package deploykit

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// readersWithOwn is the candies of a load whose project is at root: the given ones, and the content each box writes
// itself. None has a directory of its own.
func readersWithOwn(root string, candies map[string]*spec.CandyYAML, boxes ...spec.BoxMap) map[string]spec.CandyReader {
	out := map[string]spec.CandyReader{}
	add := func(name string, c *spec.CandyYAML) {
		out[name] = NewSpecCandyModel(spec.CandyModel{
			Name: name, SourceDir: root, Step: c.Step, RunOps: c.Step, File: c.File, Vars: c.Vars, Env: &spec.EnvConfig{PathAppend: c.PathAppend},
			HasContent: true, HasInstallFiles: len(c.Step) > 0 || len(c.File) > 0,
		}, spec.CandyView{Name: name})
	}
	for name, c := range candies {
		add(name, c)
	}
	for _, m := range boxes {
		for box, raw := range m {
			if img, ok := spec.DecodeBox(raw); ok {
				if name, own, ok := buildkit.OwnCandy(box, img); ok {
					add(name, own)
				}
			}
		}
	}
	return out
}

// TestBoxesOfOneNameKeepTheirOwnSteps loads two imported repositories that each have a box `web`.
// Each box gets its own step, not the other's, and its check stays on the box (DESIGN D-CANDY-2,
// D-CANDY-9).
func TestBoxesOfOneNameKeepTheirOwnSteps(t *testing.T) {
	project := func(command string) *spec.UnifiedFile {
		return &spec.UnifiedFile{
			Box: spec.BoxMap{"web": spec.EncodeBox(spec.BoxConfig{From: "source-image", Require: []spec.CandyRef{"tool"}, Step: []spec.Step{
				{Run: "its own step", Command: command, Guard: &spec.Guard{Creates: "/own"}},
				{Check: "the step ran", Command: "test -e /own"},
			}})},
			PluginKinds: map[string]map[string]json.RawMessage{
				"source": {"source-image": json.RawMessage(`{"description":"The source","oci":"docker.io/library/alpine:3.22","os":"fedora"}`)},
				"os":     {"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","init":{"container":"supervisord","system":"systemd"}}`)},
			},
		}
	}
	uf := &spec.UnifiedFile{Namespaces: map[string]*spec.UnifiedFile{"one": project("echo one > /own"), "two": project("echo two > /own")}}
	cfg := uf.ProjectConfig()
	candies := readersWithOwn(t.TempDir(), map[string]*spec.CandyYAML{"tool": {}}, uf.Namespaces["one"].Box, uf.Namespaces["two"].Box)
	for ns, want := range map[string]string{"one": "echo one > /own", "two": "echo two > /own"} {
		img, err := buildkit.ResolveBox(cfg, ns+".web", "t", t.TempDir(), buildkit.ResolveOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if len(img.Candy) != 2 || img.Candy[0] != "tool" || candies[img.Candy[1]] == nil {
			t.Fatalf("%s.web has the candies %v, want the one it requires and then its own", ns, img.Candy)
		}
		if steps := candies[img.Candy[1]].Steps(); len(steps) != 1 || steps[0].Command != want {
			t.Errorf("%s.web runs %v, want only %q", ns, steps, want)
		}
		chain, err := BoxCandyChain(cfg, candies, ns+".web")
		if err != nil || !slices.Equal(chain, img.Candy) {
			t.Errorf("the chain of %s.web is %v (%v), want %v", ns, chain, err, img.Candy)
		}
	}
	if _, _, ok := buildkit.OwnCandy("plain", spec.BoxConfig{Step: []spec.Step{{Check: "only a check", Command: "true"}}}); ok {
		t.Error("a box with checks only has no content of its own")
	}
}

// TestABoxBuildsItsOwnStepLast builds a box and a box that starts from it with podman. Each has a
// `run:` step of its own, which runs after the steps of the candies it requires (DESIGN D-CANDY-2).
// The labels of the images hold the box's own check and no `run:` step (D-CANDY-9).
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
	page := "the page"
	cfg := (&spec.UnifiedFile{
		Default: &spec.DocumentDefault{ImageRegistry: "localhost"},
		Box: spec.BoxMap{
			"web": spec.EncodeBox(spec.BoxConfig{From: "source-image", Require: []spec.CandyRef{"zeta", "alpha"}, Step: append(line("own-of-web"), spec.Step{Check: "web is complete", Command: "grep -q own-of-web /order"})}),
			"docs": spec.EncodeBox(spec.BoxConfig{From: "web", Require: []spec.CandyRef{"tools"},
				Vars: map[string]string{"TOPIC": "charly"}, PathAppend: []string{"/opt/docs"},
				File: map[string]spec.File{"/etc/${TOPIC}": {Content: &page}, "${HOME}/notes": {Content: &page, Scope: "user"}}, Step: append(line("own-of-docs"), spec.Step{Check: "docs is complete", Command: "grep -q own-of-docs /order"})}),
		},
		PluginKinds: map[string]map[string]json.RawMessage{
			"source": {"source-image": json.RawMessage(`{"description":"The source","oci":"` + source + `","os":"fedora"}`)},
			"os":     {"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","init":{"container":"supervisord","system":"systemd"}}`)},
		},
	}).ProjectConfig()
	candies := map[string]*spec.CandyYAML{}
	for _, n := range []string{"alpha", "zeta", "tools"} {
		candies[n] = &spec.CandyYAML{Step: line(n)}
	}
	g := NewRenderGenerator()
	g.Dir, g.BuildDir = dir, filepath.Join(dir, ".build")
	g.Containerfiles = map[string]string{}
	g.Candies = readersWithOwn(dir, candies, cfg.Box)
	g.EmitBakedPlugins = func(*strings.Builder, string, []string) error { return nil }
	g.ValidateTextEgress = func(string, string) error { return nil }
	g.CollectBoxEndpoints = func(string) (map[string]spec.Endpoint, error) { return nil, nil }
	g.CollectBoxVolume = func(string, string) ([]VolumeMount, error) { return nil, nil }
	g.Boxes = map[string]*buildkit.ResolvedBox{}
	for _, n := range names {
		img, err := buildkit.ResolveBox(cfg, n, tag, dir, buildkit.ResolveOpts{})
		if err != nil {
			t.Fatal(err)
		}
		g.Boxes[n] = img
	}
	g.Config = cfg
	var err error
	if g.GlobalOrder, err = GlobalCandyOrder(g.Boxes, g.Candies); err != nil {
		t.Fatal(err)
	}
	if err := g.RenderPrepAll(); err != nil {
		t.Fatal(err)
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
		labels, err := exec.Command("podman", "inspect", "--format", "{{json .Config.Labels}}", image).Output()
		var written map[string]string
		if err != nil || json.Unmarshal(labels, &written) != nil {
			t.Fatalf("the labels of %s: %s (%v)", n, labels, err)
		}
		var described spec.LabelDescriptionSet
		if err := json.Unmarshal([]byte(written[spec.LabelDescription]), &described); err != nil {
			t.Fatalf("the description label of %s: %v", n, err)
		}
		if len(described.Box) != 1 || len(described.Box[0].Step) != 1 || described.Box[0].Step[0].Check != n+" is complete" {
			t.Errorf("the label of %s has for the box %+v, want its one check", n, described.Box)
		}
		if want := map[string]string{"docs": "charly"}[n]; described.Box[0].Vars["TOPIC"] != want {
			t.Errorf("the label of %s has the variables %v for its checks, want TOPIC=%q", n, described.Box[0].Vars, want)
		}
		for key, value := range written {
			if strings.Contains(value, "-own-") || strings.Contains(value, ">> /order") {
				t.Errorf("the label %s of %s names the box's own candy or a run step: %s", key, n, value)
			}
		}
		t.Logf("%s: %s; labels %s", n, strings.TrimSpace(strings.ReplaceAll(string(out), "\n", " ")), written[spec.LabelDescription])
	}
	out, err := exec.Command("podman", "run", "--rm", "localhost/docs:"+tag, "sh", "-c",
		`cat /etc/charly "$HOME/notes"; echo; stat -c %U /etc/charly "$HOME/notes"; echo "$PATH"`).CombinedOutput()
	if got := string(out); err != nil || !strings.HasPrefix(got, "the pagethe page\nroot\nuser\n") || !strings.Contains(got, "/opt/docs") {
		t.Errorf("the content of the box docs: %q (%v)", got, err)
	}
}
