package deploykit

// deploy_file_volume_node_test.go — a per-host document's `volume` node (DESIGN D-VOL-2, D-DOC-4)
// is no deploy entry: the writer neither counts it against the typed re-read nor removes it.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/kit"
	"go.yaml.in/yaml/v4"
)

const volumeNodeDoc = `web:
    pod:
        image: web
        mount:
            data: {name: web-data}
api:
    pod:
        image: api
web-data:
    volume:
        description: The engine volume charly-web-data
        type: volume
system:
    hostname: probe
`

const volumeNodeBlock = `web-data:
    volume:
        description: The engine volume charly-web-data
        type: volume
`

// TestSaveDeployConfigKeepsAVolumeNode saves a deploy set over a document that holds a `volume`
// node, through a loader that returns the deployments only (as every host loader does). The save
// passes the degraded-load guard, keeps the node byte-for-byte, writes the same bytes a second
// time, and still removes a deployment the set no longer carries. It FAILS on a writer that counts
// every non-reserved key as a deployment: the guard refuses the save.
func TestSaveDeployConfigKeepsAVolumeNode(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "charly.yml")
	t.Setenv(kit.DeployConfigEnv, dest)
	if err := os.WriteFile(dest, []byte(volumeNodeDoc), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// The loader re-reads the file's deployments, as every host loader does, and never the node.
	RegisterDeployStateHost(&StateHostMechanisms{
		LoadUnifiedDeployConfig: func(configDir string) (*DeployConfig, error) {
			return LoadDeployFile(filepath.Join(configDir, "charly.yml"))
		},
	})
	set := map[string]DeployNode{"web": {Image: "web"}, "api": {Image: "api"}}
	t.Cleanup(func() { DeployStateHost = nil })

	save := func() string {
		t.Helper()
		if err := SaveDeployConfig(&DeployConfig{Deploy: set}, concMarshalNode, nil, context.Background()); err != nil {
			t.Fatalf("SaveDeployConfig over a volume node: %v", err)
		}
		b, err := os.ReadFile(dest)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		return string(b)
	}
	first := save()
	if !strings.Contains(first, volumeNodeBlock) {
		t.Fatalf("the volume node was not kept as written:\n%s", first)
	}
	if second := save(); second != first {
		t.Fatalf("a second save changed the document:\n--- first\n%s--- second\n%s", first, second)
	}

	// A deliberate removal: `api` leaves the set and the file; the volume node stays.
	set = map[string]DeployNode{"web": {Image: "web"}}
	after := save()
	if strings.Contains(after, "\napi:") {
		t.Fatalf("the removed deployment is still written:\n%s", after)
	}
	if !strings.Contains(after, volumeNodeBlock) {
		t.Fatalf("removing a deployment dropped the volume node:\n%s", after)
	}
}

// TestCountDeployKeysSkipsANodeOfAnotherKind: the count the guard compares with the typed re-read
// is the reader's own — a top-level value with no substrate kind is no deploy entry.
func TestCountDeployKeysSkipsANodeOfAnotherKind(t *testing.T) {
	p := writeTemp(t, volumeNodeDoc)
	dc, err := LoadDeployFile(p)
	if err != nil {
		t.Fatalf("LoadDeployFile: %v", err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(volumeNodeDoc), &root); err != nil {
		t.Fatal(err)
	}
	if n := countDeployKeys(root.Content[0]); n != len(dc.Deploy) || n != 2 {
		t.Fatalf("writer counts %d deploy keys, reader read %d; want 2 (web, api)", n, len(dc.Deploy))
	}
}
