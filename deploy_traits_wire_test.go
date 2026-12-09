package sdk

// deploy_traits_wire_test.go — the WIRE half of a substrate's DECLARED #DeployTraits: every field
// the host consults must cross Describe. The D-NEST-7 host row travels as CUE #Need JSON in
// host_json, so a trait the schema declares cannot be silently absent from the host's snapshot.

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestDeployTraitsToProtoCarriesTheHostRow(t *testing.T) {
	var host spec.Need
	if err := json.Unmarshal([]byte(`{"device":{"kvm":{}, "vhost_net":{}}}`), &host); err != nil {
		t.Fatalf("build the host row: %v", err)
	}

	dt, err := deployTraitsToProto(&spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true, Host: &host})
	if err != nil {
		t.Fatalf("project the traits: %v", err)
	}
	if dt.GetVenue() != "ssh" || !dt.GetExclusiveVenue() {
		t.Fatalf("the scalar traits did not cross: %+v", dt)
	}
	if len(dt.GetHostJson()) == 0 {
		t.Fatal("the host row did not cross the wire: DeployTraits.host_json is empty")
	}
	var back spec.Need
	if err := json.Unmarshal(dt.GetHostJson(), &back); err != nil {
		t.Fatalf("decode the host row carrier: %v", err)
	}
	if _, ok := back.Device["kvm"]; !ok {
		t.Fatalf("the decoded host row lacks kvm: %+v", back.Device)
	}

	none, err := deployTraitsToProto(&spec.DeployTraits{Venue: "shell", MachineVenue: true})
	if err != nil {
		t.Fatalf("project traits without a host row: %v", err)
	}
	if len(none.GetHostJson()) != 0 {
		t.Fatalf("a kind that declares no host row carried one: %q", none.GetHostJson())
	}
}
