package loaderkit

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestBuildDeployNodeSplitsMappingFromSnapshot(t *testing.T) {
	threaded := spec.Threaded{
		DeployTraits: map[string]*spec.DeployTraits{
			"vm": {Venue: "ssh"},
		},
	}
	pn := spec.ParsedNode{
		Name: "cachyos-vm-deploy",
		Disc: "vm",
		Body: json.RawMessage(`{"from": "cachyos-vm:golden"}`),
	}
	dn, err := BuildDeployNode(pn, threaded)
	if err != nil {
		t.Fatalf("BuildDeployNode(mapping form): %v", err)
	}
	if dn.From != "cachyos-vm" {
		t.Errorf("dn.From = %q, want cachyos-vm", dn.From)
	}
	if dn.FromSnapshot != "golden" {
		t.Errorf("dn.FromSnapshot = %q, want golden (the mapping-form name:tag split is missing)", dn.FromSnapshot)
	}
}

// TestBuildDeployNodeKeepsImageBackedMappingFromWhole — the mapping form of an image-backed
// substrate (a pod) keeps its `from:` whole: the box, source or pod it names is never split into
// the snapshot fields, even when the value carries a ':'. The vm mapping form above splits.
func TestBuildDeployNodeKeepsImageBackedMappingFromWhole(t *testing.T) {
	threaded := spec.Threaded{
		DeployTraits: map[string]*spec.DeployTraits{
			"vm":  {Venue: "ssh"},
			"pod": {Venue: "container", ImageBacked: true},
		},
	}
	pn := spec.ParsedNode{
		Name: "web-deploy",
		Disc: "pod",
		Body: json.RawMessage(`{"from": "web:1"}`),
	}
	dn, err := BuildDeployNode(pn, threaded)
	if err != nil {
		t.Fatalf("BuildDeployNode(pod mapping form): %v", err)
	}
	if dn.From != "web:1" || dn.FromSnapshot != "" || dn.Image != "" {
		t.Errorf("pod mapping from: got From=%q FromSnapshot=%q Image=%q, want From=web:1 alone", dn.From, dn.FromSnapshot, dn.Image)
	}
}
