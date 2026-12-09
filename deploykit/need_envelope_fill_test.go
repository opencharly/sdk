package deploykit

// need_envelope_fill_test.go — the envelope constructor keeps each candy's RESOLVED need on the
// scanned view the render-prep gather reads (D-HW-1, D-CAP-6): NewRenderGeneratorFromProject wraps
// rp.Candies into the CandyModel adapters, and RawCandyPair returns the view carrying Need.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestNewRenderGeneratorFromProject_CarriesNeedOnCandies(t *testing.T) {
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
		CandyModels: map[string]spec.CandyModel{
			"kvm-candy": {Name: "kvm-candy"},
		},
		Candies: map[string]spec.CandyView{
			"kvm-candy": {Name: "kvm-candy", Need: candyNeed},
		},
	}

	g, err := NewRenderGeneratorFromProject(context.Background(), nil, rp, t.TempDir(), false, nil)
	if err != nil {
		t.Fatalf("NewRenderGeneratorFromProject: %v", err)
	}
	reader, ok := g.Candies["kvm-candy"].(spec.CandyReader)
	if !ok {
		t.Fatal("the envelope candy is not a CandyReader, so the render-prep cannot read its need")
	}
	_, view, ok := RawCandyPair(reader)
	if !ok {
		t.Fatal("RawCandyPair returned no view for the envelope candy")
	}
	if _, ok := view.Need.Device["kvm"]; !ok {
		t.Fatalf("the view's Need lacks the declared device kvm: %+v", view.Need.Device)
	}
}
