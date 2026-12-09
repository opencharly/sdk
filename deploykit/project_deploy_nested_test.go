package deploykit

// project_deploy_nested_test.go — the derivation → merge → grant-input chain (D-NEST-7, D-CAP-6,
// D-HW-1): ProjectDeployConfig(uf) is the deployments section MergeDeployOntoMetadata reads, so a
// nested node's derived parent need must be there, and the merge must put it in meta.Need — the
// value the pod grant reads.

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestProjectDeployConfigCarriesDerivedNeedsIntoTheGrant(t *testing.T) {
	uf := &spec.UnifiedFile{Deploy: map[string]spec.Deploy{
		"sandbox":       {Target: "pod"},
		"sandbox.guest": {Target: "vm"},
	}}

	dc := ProjectDeployConfig(uf)
	if dc == nil {
		t.Fatal("ProjectDeployConfig returned nil for a project with deploys")
	}
	sandbox, ok := dc.Deploy["sandbox"]
	if !ok {
		t.Fatalf("dc.Deploy lost the sandbox entry: %v", dc.Deploy)
	}
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := sandbox.Need.Device[want]; !ok {
			t.Errorf("the per-host deploy entry lacks %q, want the D-NEST-7 derivation: %+v", want, sandbox.Need.Device)
		}
	}

	meta := spec.BoxMetadata{}
	MergeDeployOntoMetadata(&meta, dc, "sandbox", "")
	for _, want := range []string{"kvm", "vhost_net"} {
		if _, ok := meta.Need.Device[want]; !ok {
			t.Errorf("meta.Need (the grant input) lacks %q after the merge: %+v", want, meta.Need.Device)
		}
	}
}
