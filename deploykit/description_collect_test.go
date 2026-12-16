package deploykit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// description_collect_test.go — sdk-level coverage for CollectDescriptions / BakeableSteps,
// relocated out of charly/description_collect.go (FLOOR-SLIM Unit 4). Proves the moved code
// LIVE in the sdk gate, mirroring config_candy_chain_test.go's fixture conventions.

// TestCollectDescriptions_BakesPluginFileCheck is the main-repo equivalent of the box/fedora
// "confirm a migrated plugin: file check baked into the ai.opencharly.description label"
// verify: a candy plan carrying a deterministic `file:` check is collected
// into the LabelDescriptionSet (the payload of the ai.opencharly.description OCI label). Baking
// is verb-agnostic (BakeableSteps collects every check step regardless of verb), so the
// file checks across the corpus bake exactly like any check.
func TestCollectDescriptions_BakesPluginFileCheck(t *testing.T) {
	layers := map[string]spec.CandyReader{
		"redis": NewSpecCandyModel(
			spec.CandyModel{Step: []spec.Step{
				{Check: "the redis binary exists", ID: "redis-binary", Verb: "file", Input: map[string]any{"path": "/usr/bin/redis-server"}},
			}},
			spec.CandyView{Name: "redis", Description: "redis store"},
		),
	}
	cfg := &spec.Config{Box: spec.BoxMap{
		"redis-box": spec.EncodeBox(spec.BoxConfig{Require: []spec.CandyRef{"redis"}}),
	}}

	set := CollectDescriptions(cfg, layers, "redis-box", nil)
	if set == nil || len(set.Candy) != 1 {
		t.Fatalf("CollectDescriptions = %+v, want one candy description", set)
	}
	baked := set.Candy[0].Step
	if len(baked) != 1 {
		t.Fatalf("baked plan = %+v, want the one file check", baked)
	}
	input, _ := baked[0].Input.(map[string]any)
	if baked[0].Verb != "file" || input["path"] != "/usr/bin/redis-server" {
		t.Errorf("baked step = verb %q input %v, want the authored file check", baked[0].Verb, baked[0].Input)
	}
}

// TestBakeableSteps_ChecksOnly holds D-CANDY-9: a label step is a check, never an install step.
func TestBakeableSteps_ChecksOnly(t *testing.T) {
	baked := BakeableSteps([]spec.Step{
		{Check: "the binary exists", Verb: "file", Input: map[string]any{"path": "/usr/bin/x"}},
		{HarnessCheck: "the dashboard looks populated"},
		{Run: "install it", Command: "true"},
		{HarnessRun: "tidy up"},
	})
	if len(baked) != 2 || baked[0].Check == "" || baked[1].HarnessCheck == "" {
		t.Fatalf("BakeableSteps = %+v, want the check and the harness_check", baked)
	}
}
