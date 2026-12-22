package deploykit

// need_label_gather_test.go — the build-side gather of the stack's need (D-HW-1, D-CAP-6): the
// box's resolved need unioned with each candy's resolved need, read from the scanned view the
// CandyModel wraps, into the ai.opencharly.need label the render emits.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/internal/needtest"
	"github.com/opencharly/spec/spec"
)

func TestBuildBakedMetadata_NeedUnion(t *testing.T) {
	var boxNeed, candyNeed spec.Need
	if err := json.Unmarshal([]byte(`{"gpu":{"amd":{"memory":"8G"}}}`), &boxNeed); err != nil {
		t.Fatalf("build the box need: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"device":{"kvm":{}}}`), &candyNeed); err != nil {
		t.Fatalf("build the candy need: %v", err)
	}

	g := NewRenderGenerator()
	g.Config = &spec.Config{}
	g.Candies = map[string]CandyModel{}
	g.Boxes = map[string]*buildkit.ResolvedBox{
		"gpu-box": {ResolvedBox: spec.ResolvedBox{
			Name: "gpu-box",
			User: "charly",
			Home: "/home/charly",
			Need: boxNeed,
		}},
	}
	g.Candies = map[string]CandyModel{
		"gpu-candy": NewSpecCandyModel(spec.CandyModel{Name: "gpu-candy"}, spec.CandyView{Name: "gpu-candy", Need: candyNeed}),
	}

	meta, err := g.buildBakedMetadata("gpu-box", []string{"gpu-candy"})
	if err != nil {
		t.Fatalf("buildBakedMetadata: %v", err)
	}
	if got := needtest.Entries(t, meta.Need, "gpu")["amd"]["memory"]; got != "8G" {
		t.Fatalf("meta.Need gpu amd memory = %q, want 8G (the box's member)", got)
	}
	if _, ok := needtest.Entries(t, meta.Need, "device")["kvm"]; !ok {
		t.Fatalf("meta.Need device kvm missing (the candy's member): %+v", needtest.Entries(t, meta.Need, "device"))
	}
	// The emitted LABEL, not only the computed field: the formatter the render calls must carry it.
	var b strings.Builder
	g.WriteLabels(&b, meta, "gpu-box")
	if !strings.Contains(b.String(), "LABEL ai.opencharly.need=") {
		t.Fatalf("the emitted labels carry no ai.opencharly.need:\n%s", b.String())
	}
	if !strings.Contains(b.String(), `"kvm"`) {
		t.Fatalf("the emitted ai.opencharly.need label lacks the kvm device:\n%s", b.String())
	}
}

func TestBuildBakedMetadata_NeedUnionDoesNotMutateBox(t *testing.T) {
	var boxNeed, candyNeed spec.Need
	if err := json.Unmarshal([]byte(`{"gpu":{"amd":{"memory":"8G"}}}`), &boxNeed); err != nil {
		t.Fatalf("build the box need: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"gpu":{"nvidia":{"memory":"4G"}}}`), &candyNeed); err != nil {
		t.Fatalf("build the candy need: %v", err)
	}

	g := NewRenderGenerator()
	g.Config = &spec.Config{}
	g.Candies = map[string]CandyModel{}
	g.Boxes = map[string]*buildkit.ResolvedBox{
		"gpu-box": {ResolvedBox: spec.ResolvedBox{Name: "gpu-box", User: "charly", Home: "/home/charly", Need: boxNeed}},
	}
	g.Candies = map[string]CandyModel{
		"gpu-candy": NewSpecCandyModel(spec.CandyModel{Name: "gpu-candy"}, spec.CandyView{Name: "gpu-candy", Need: candyNeed}),
	}

	meta, err := g.buildBakedMetadata("gpu-box", []string{"gpu-candy"})
	if err != nil {
		t.Fatalf("buildBakedMetadata: %v", err)
	}
	if len(needtest.Entries(t, meta.Need, "gpu")) != 2 {
		t.Fatalf("meta.Need: gpu = %+v, want both amd and nvidia", needtest.Entries(t, meta.Need, "gpu"))
	}
	box := g.Boxes["gpu-box"].Need
	if _, ok := needtest.Entries(t, box, "gpu")["nvidia"]; ok {
		t.Fatalf("the gather mutated the resolved box's Need (nvidia leaked into Boxes): %+v", needtest.Entries(t, box, "gpu"))
	}
	if len(needtest.Entries(t, box, "gpu")) != 1 {
		t.Fatalf("the resolved box's Need: gpu = %+v, want only amd", needtest.Entries(t, box, "gpu"))
	}
}
