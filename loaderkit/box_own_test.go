package loaderkit

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
)

// TestBoxesOfOneNameKeepTheirOwnSteps loads two imported repositories that each have a box `web`.
// Each box gets its own step, not the other's, and its check stays on the box (DESIGN D-CANDY-2,
// D-CANDY-9).
func TestBoxesOfOneNameKeepTheirOwnSteps(t *testing.T) {
	project := func(command string) *spec.UnifiedFile {
		return &spec.UnifiedFile{
			Box: spec.BoxMap{"web": spec.EncodeBox(spec.BoxConfig{From: "source-image", Step: []spec.Step{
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
	scanned, err := ProjectCandiesScanned(uf, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	candies := FinalizeScannedCandies(scanned, nil)
	cfg := uf.ProjectConfig()
	for ns, want := range map[string]string{"one": "echo one > /own", "two": "echo two > /own"} {
		img, err := buildkit.ResolveBox(cfg, ns+".web", "t", t.TempDir(), buildkit.ResolveOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if len(img.Candy) != 1 || candies[img.Candy[0]] == nil {
			t.Fatalf("%s.web has the candies %v, want its own one, in the load", ns, img.Candy)
		}
		if steps := candies[img.Candy[0]].Steps(); len(steps) != 1 || steps[0].Command != want {
			t.Errorf("%s.web runs %v, want only %q", ns, steps, want)
		}
		chain, err := deploykit.BoxCandyChain(cfg, candies, ns+".web")
		if err != nil || len(chain) != 1 || chain[0] != img.Candy[0] {
			t.Errorf("the chain of %s.web is %v (%v), want %v", ns, chain, err, img.Candy)
		}
	}
	if _, _, ok := buildkit.OwnCandy("plain", spec.BoxConfig{Step: []spec.Step{{Check: "only a check", Command: "true"}}}); ok {
		t.Error("a box with checks only has no content of its own")
	}
}
