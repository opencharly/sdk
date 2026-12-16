package loaderkit

// materialize_wire_backedge_test.go — opencharly/charly#1295: a box reached through an import must
// still resolve a `from:` that names the AUTHORING project's own alias after the graph crosses the
// executor wire, and take its format from the os of the source that chain ends at.
//
// The case is the real one: distro-cachyos imports pod-whisper, and pod-whisper imports
// distro-cachyos under the alias `cachyos`; pod-whisper's `whisper` box starts from
// `cachyos.cachyos`. Inside distro-cachyos that alias is a BACK-EDGE (the ancestor the loader
// already mounted); the materialized wire keeps it, so the box resolves its from: chain across the
// edge and takes its format from the os of the source the chain ends at.

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

func TestRoundTripResolvesAFromThroughTheImportBackEdge(t *testing.T) {
	root := &spec.UnifiedFile{RootDir: "/repo/distro-cachyos", Box: spec.BoxMap{
		"cachyos": []byte(`{"from":"cachyos-image"}`),
	}, PluginKinds: map[string]map[string]json.RawMessage{
		"source": {"cachyos-image": json.RawMessage(`{"description":"CachyOS base image","oci":"docker.io/cachyos/cachyos-v3:latest","os":"cachyos"}`)},
		"os":     {"cachyos": json.RawMessage(`{"description":"CachyOS","family":"cachyos","package_manager":"pacman","init":{"container":"supervisord","system":"systemd"}}`)},
	}}
	child := &spec.UnifiedFile{RootDir: "/repo/pod-whisper", Box: spec.BoxMap{
		"whisper": []byte(`{"from":"cachyos.cachyos"}`),
	}}
	root.Namespaces = map[string]*spec.UnifiedFile{"pod-whisper": child}
	child.Namespaces = map[string]*spec.UnifiedFile{"cachyos": root} // the mutual import

	data, err := MarshalMaterialized(root)
	if err != nil {
		t.Fatalf("MarshalMaterialized: %v", err)
	}
	var got spec.UnifiedFile
	if err := UnmarshalMaterialized(data, &got); err != nil {
		t.Fatalf("UnmarshalMaterialized: %v", err)
	}

	cfg := got.ProjectConfig()
	sub, ok := cfg.Namespaces["pod-whisper"]
	if !ok {
		t.Fatal("the imported namespace must survive the round-trip")
	}
	if sub.Namespaces["cachyos"] == nil {
		t.Fatal("the back-edge alias `cachyos` must be restored: it is what the child's from: resolves through")
	}
	// The mechanism the renderer uses: resolve the box in the child, walk its from: across the
	// restored back-edge to the root's source, and take the format from that source's os.
	rb, err := buildkit.ResolveBox(sub, "whisper", "test", "", buildkit.ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox(whisper): %v", err)
	}
	if len(rb.BuildFormats) != 1 || rb.BuildFormats[0] != "pac" {
		t.Fatalf("build formats through the back-edge = %v, want [pac]", rb.BuildFormats)
	}
	if len(rb.Distro) == 0 || rb.Distro[0] != "cachyos" {
		t.Fatalf("distro cascade through the back-edge = %v, want it to start at cachyos", rb.Distro)
	}
}
