package deploykit

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// need_label_write_test.go — the build-side emission of ai.opencharly.need (D-HW-1, D-CAP-6):
// the box's need is written as the label BoxMetadata.Need reads back, and an empty need writes
// nothing.

func TestWriteLabels_NeedLabel(t *testing.T) {
	var need spec.Need
	if err := json.Unmarshal([]byte(`{"gpu":{"amd":{"memory":"8G"}},"device":{"kvm":{}},"isolation":{},"outbound":{"internet":{}}}`), &need); err != nil {
		t.Fatalf("build the fixture need: %v", err)
	}
	var b strings.Builder
	var g Generator
	g.WriteLabels(&b, &spec.BakedLabelSet{Box: "x", Need: need}, "x")

	for _, line := range joinedDockerfileLines(b.String()) {
		if !strings.HasPrefix(line, "LABEL "+spec.LabelNeed+"=") {
			continue
		}
		for _, want := range []string{`"gpu"`, `"amd"`, "8G", `"device"`, `"kvm"`, `"isolation"`, `"outbound"`, `"internet"`} {
			if !strings.Contains(line, want) {
				t.Fatalf("need label line %q lacks %q", line, want)
			}
		}
		return
	}
	t.Fatalf("no %s label emitted; output:\n%s", spec.LabelNeed, b.String())
}

func TestWriteLabels_NoNeedLabelWhenEmpty(t *testing.T) {
	var b strings.Builder
	var g Generator
	g.WriteLabels(&b, &spec.BakedLabelSet{Box: "x"}, "x")
	if strings.Contains(b.String(), spec.LabelNeed) {
		t.Fatalf("an empty need must emit no %s label; output:\n%s", spec.LabelNeed, b.String())
	}
}
