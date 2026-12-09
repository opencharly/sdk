package deploykit

// need_envelope_fill_test.go — the PRODUCTION fill of the gather's input (D-HW-1, D-CAP-6): the
// one production constructor, NewRenderGeneratorFromProject, must carry the envelope's candy
// needs into Generator.CandyNeeds, so buildBakedMetadata's union puts a candy's declared need into
// ai.opencharly.need. Before the fill, CandyNeeds stayed nil and a candy's need was silently
// dropped. (The gather's consumption of CandyNeeds is proven end-to-end by
// TestBuildBakedMetadata_NeedUnion; this control drives the shipped constructor, which cannot run
// the render-prep gather itself — the plugin-build constructor leaves Config nil by design.)

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestNewRenderGeneratorFromProject_FillsCandyNeeds(t *testing.T) {
	var candyNeed spec.Need
	if err := json.Unmarshal([]byte(`{"device":{"kvm":{}}}`), &candyNeed); err != nil {
		t.Fatalf("build the candy need: %v", err)
	}
	rp := &spec.ResolvedProject{
		Boxes: map[string]spec.ResolvedBoxView{
			"gpu-box": {
				Name:             "gpu-box",
				EffectiveVersion: "2026.001.0000",
				Registry:         "ghcr.io/opencharly",
				Tag:              "2026.001.0000",
			},
		},
		Candies: map[string]spec.CandyView{
			"kvm-candy": {Name: "kvm-candy", Need: candyNeed},
		},
	}

	g, err := NewRenderGeneratorFromProject(context.Background(), nil, rp, t.TempDir(), false, nil)
	if err != nil {
		t.Fatalf("NewRenderGeneratorFromProject: %v", err)
	}
	got, ok := g.CandyNeeds["kvm-candy"]
	if !ok {
		t.Fatalf("the constructor never filled CandyNeeds from the envelope: %+v", g.CandyNeeds)
	}
	if _, ok := got.Device["kvm"]; !ok {
		t.Fatalf("CandyNeeds[kvm-candy] lacks the declared device kvm: %+v", got.Device)
	}
}
