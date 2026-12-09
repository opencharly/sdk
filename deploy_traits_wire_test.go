package sdk

// deploy_traits_wire_test.go — the WIRE half of a substrate's DECLARED #DeployTraits: the real
// capability projection must carry every field the host consults. The D-NEST-7 host row travels
// as CUE #Need JSON in host_json, so a trait the schema declares cannot be silently absent from
// the host's snapshot. The control drives BuildCapabilities (the shipped path), not the helper.

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestBuildCapabilitiesCarriesTheDeployTraitsHostRow(t *testing.T) {
	var host spec.Need
	if err := json.Unmarshal([]byte(`{"device":{"kvm":{}, "vhost_net":{}}}`), &host); err != nil {
		t.Fatalf("build the host row: %v", err)
	}

	caps, err := BuildCapabilities("2026.261.1747",
		[]ProvidedCapability{
			{Class: "kind", Word: "vm", DeployTraits: &spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true, Host: &host}},
			{Class: "kind", Word: "local", DeployTraits: &spec.DeployTraits{Venue: "shell", MachineVenue: true}},
		}, testSchemaFS(), "schema")
	if err != nil {
		t.Fatalf("BuildCapabilities: %v", err)
	}

	var vm, local bool
	for _, c := range caps.GetProvided() {
		switch c.GetWord() {
		case "vm":
			vm = true
			dt := c.GetDeployTraits()
			if dt == nil || dt.GetVenue() != "ssh" || !dt.GetExclusiveVenue() {
				t.Fatalf("the vm capability's scalar traits did not cross: %+v", dt)
			}
			if len(dt.GetHostJson()) == 0 {
				t.Fatal("the vm capability's host row did not cross the wire: deploy_traits.host_json is empty")
			}
			var back spec.Need
			if err := json.Unmarshal(dt.GetHostJson(), &back); err != nil {
				t.Fatalf("decode the host row carrier: %v", err)
			}
			if _, ok := back.Device["kvm"]; !ok {
				t.Fatalf("the decoded host row lacks kvm: %+v", back.Device)
			}
		case "local":
			local = true
			if dt := c.GetDeployTraits(); dt == nil || len(dt.GetHostJson()) != 0 {
				t.Fatalf("a kind that declares no host row carried one: %+v", dt)
			}
		}
	}
	if !vm || !local {
		t.Fatalf("capabilities missing: vm=%v local=%v", vm, local)
	}
}
