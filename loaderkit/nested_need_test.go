package loaderkit

// nested_need_test.go — the resolve step D-NEST-7 owns: a deploy tree (dotted keys, D-NEST-4)
// carrying a vm inside a pod gives the parent kvm+vhost_net, and a pod inside it gives the parent
// fuse+tun and userns; a local child adds nothing. The step runs in ProjectResolvedProject over
// the resolved deploy map.

import (
	"testing"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
)

func TestResolvedDeployTreeDerivesNestedParentNeeds(t *testing.T) {
	rp := &spec.ResolvedProject{Deploy: map[string]*spec.Deploy{
		"sandbox":        {Target: "pod"},
		"sandbox.guest":  {Target: "vm"},
		"sandbox.nested": {Target: "pod"},
		"plain":          {Target: "pod"},
		"plain.shell":    {Target: "local"},
	}}

	deploykit.DeriveNestedParentNeeds(rp.Deploy)

	devices := rp.Deploy["sandbox"].Need.Device
	for _, want := range []string{"kvm", "vhost_net", "fuse", "tun"} {
		if _, ok := devices[want]; !ok {
			t.Errorf("sandbox.Need.Device lacks %q, want it derived from the nested nodes: %+v", want, devices)
		}
	}
	if _, ok := rp.Deploy["sandbox"].Need.Isolation["userns"]; !ok {
		t.Errorf("sandbox.Need.Isolation lacks userns, want it derived from the nested pod: %+v", rp.Deploy["sandbox"].Need.Isolation)
	}
	if len(rp.Deploy["plain"].Need.Device) != 0 {
		t.Errorf("plain.Need.Device = %+v, want nothing (a local child adds nothing)", rp.Deploy["plain"].Need.Device)
	}
	if len(rp.Deploy["sandbox.guest"].Need.Device) != 0 {
		t.Errorf("the child's own Need was mutated: %+v", rp.Deploy["sandbox.guest"].Need.Device)
	}
}
