package deploykit

// deploy_need_merge_test.go — the deployment's resolved need joins the stack union the grant
// reads (D-CAP-6, D-HW-1): MergeDeployOntoMetadata adds the deploy entry's Need — its authored
// need plus D-NEST-7's tree-position needs — to the image label's need.

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/sdk/internal/needtest"
	"github.com/opencharly/spec/spec"
)

func TestMergeDeployOntoMetadataUnionsTheDeployNeed(t *testing.T) {
	var labelNeed, deployNeed spec.Need
	if err := json.Unmarshal([]byte(`{"gpu":{"amd":{"memory":"8G"}}}`), &labelNeed); err != nil {
		t.Fatalf("build the label need: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"device":{"kvm":{}}}`), &deployNeed); err != nil {
		t.Fatalf("build the deploy need: %v", err)
	}
	meta := spec.BoxMetadata{Need: labelNeed}
	dc := &DeployConfig{Deploy: map[string]DeployNode{
		"box": {Target: "pod", Need: deployNeed},
	}}

	MergeDeployOntoMetadata(&meta, dc, "box", "")

	if got := needtest.Entries(t, meta.Need, "gpu")["amd"]["memory"]; got != "8G" {
		t.Errorf("meta.Need: gpu.amd.memory = %q, want the label's 8G", got)
	}
	if _, ok := needtest.Entries(t, meta.Need, "device")["kvm"]; !ok {
		t.Errorf("meta.Need: device = %+v, want the deploy's kvm from the tree-position derivation", needtest.Entries(t, meta.Need, "device"))
	}
}
