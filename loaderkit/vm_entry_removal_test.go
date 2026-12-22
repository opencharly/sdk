package loaderkit

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// TestRemoveVmDeployEntryKeepsOtherKindsOnDisk removes the entry of the VM entity `arch` from a
// per-host file through the real loader, the locked cycle and the real writer, and reads the file
// back: the pod and the local deployment whose `from:` is also `arch` stay in it.
func TestRemoveVmDeployEntryKeepsOtherKindsOnDisk(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), spec.UnifiedFileName)
	t.Setenv(kit.DeployConfigEnv, path)
	doc := "web:\n  pod:\n    from: arch\nworkstation:\n  local:\n    from: arch\ncheck-vm:\n  vm:\n    from: arch\n"
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	threaded := func() spec.Threaded {
		th := hostPopulatedThreaded()
		th.DeployTraits = substrateTraits()
		return th
	}
	read := func() (*deploykit.DeployConfig, error) {
		uf, ok, err := LoadUnified(filepath.Dir(path), LoadSeamsFromExecutor(&degradedExecutorMock{threaded: threaded}))
		if err != nil || !ok {
			return nil, err
		}
		return deploykit.ProjectDeployConfig(uf), nil
	}
	save := func(dc *deploykit.DeployConfig) error {
		return deploykit.SaveDeployConfig(dc, func(_ string, node *deploykit.DeployNode) (*yaml.Node, error) {
			return deploykit.MarshalDeployNode(node)
		}, read, ctx)
	}
	if err := deploykit.RemoveVmDeployEntry("vm:arch", save, read, ctx); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the file after the removal:\n%s", written)
	var got map[string]any
	if err := yaml.Unmarshal(written, &got); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"web": true, "workstation": true, "check-vm": false} {
		if _, kept := got[name]; kept != want {
			t.Errorf("entry %q kept = %v, want %v", name, kept, want)
		}
	}
}
