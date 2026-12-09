package loaderkit

// nested_need_test.go — the RESOLVE WIRING D-NEST-7 owns. The deploy tree (dotted keys, D-NEST-4)
// is carried by the unified file; ProjectResolvedProject must project it with each nested node's
// host row unioned into its parent's resolved Need. The control fails if the derivation call is
// deleted from the assembler.

import (
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

func TestProjectResolvedProject_DerivesNestedParentNeeds(t *testing.T) {
	uf := &spec.UnifiedFile{Deploy: map[string]spec.Deploy{
		"sandbox":        {Target: "pod"},
		"sandbox.guest":  {Target: "vm"},
		"sandbox.nested": {Target: "pod"},
		"plain":          {Target: "pod"},
		"plain.shell":    {Target: "local"},
	}}

	rp, err := ProjectResolvedProject(&spec.Config{}, nil, uf, &buildkit.DistroConfig{}, &buildkit.BuilderConfig{}, nil, t.TempDir(), "2026.1.1", "2026.1.1", projectTestSeams(), nil, nil)
	if err != nil {
		t.Fatalf("ProjectResolvedProject: %v", err)
	}

	parent := rp.Deploy["sandbox"]
	if parent == nil {
		t.Fatalf("rp.Deploy lost the sandbox entry: %v", rp.Deploy)
	}
	for _, want := range []string{"kvm", "vhost_net", "fuse", "tun"} {
		if _, ok := parent.Need.Device[want]; !ok {
			t.Errorf("sandbox.Need.Device lacks %q, want it derived from the nested nodes: %+v", want, parent.Need.Device)
		}
	}
	if _, ok := parent.Need.Isolation["userns"]; !ok {
		t.Errorf("sandbox.Need.Isolation lacks userns, want it derived from the nested pod: %+v", parent.Need.Isolation)
	}
	plain := rp.Deploy["plain"]
	if plain == nil || len(plain.Need.Device) != 0 {
		t.Errorf("plain.Need.Device = %+v, want nothing (a local child adds nothing)", plain.Need.Device)
	}
	if child := rp.Deploy["sandbox.guest"]; child == nil || len(child.Need.Device) != 0 {
		t.Errorf("the child's own Need was mutated: %+v", child.Need.Device)
	}
}
