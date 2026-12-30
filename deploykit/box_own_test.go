package deploykit

import (
	"encoding/json"
	"slices"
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
