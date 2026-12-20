package deploykit

import (
	"testing"

	"go.yaml.in/yaml/v4"
)

func mustYAMLNode(t *testing.T, s string) *yaml.Node {
	t.Helper()
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(s), &n); err != nil {
		t.Fatal(err)
	}
	return n.Content[0]
}

// A deploy with an EMPTY target but a POD-WORKLOAD indicator (an image, a realized publication
// record, or an authored publish) is a POD — the default substrate — NOT a targetless group.
// Misclassifying it as group writes a pod-only field under group:, which #GroupInput rejects at
// the next load (the 2026-07 config corruption, then on the pod's port record). Only a truly members-only deploy (no own workload) stays a group.
func TestDeployDiscForEntity_PodWorkloadNotGroup(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"publication -> pod", "publication:\n  ssh: {address: 127.0.0.1, port: 41235, mode: derived}\n", "pod"},
		{"publish -> pod", "publish:\n  web: {port: 41236}\n", "pod"},
		{"image -> pod", "image: ghcr.io/opencharly/x:latest\n", "pod"},
		{"resolved_image -> pod", "resolved_image: ghcr.io/opencharly/x@sha256:abc\n", "pod"},
		{"volume_project_checked -> pod", "volume_project_checked: true\n", "pod"},
		// A no-overlay PrepareVenue state patch can carry ONLY the authored engine selector
		// (opencharly/charly#1109). engine is pod-only, so the entry must still be a pod.
		{"engine-only -> pod", "engine: containerd\n", "pod"},
		{"no workload -> group", "disposable: true\n", "group"},
		{"explicit host target -> local", "target: host\n", "local"},
		{"explicit pod target -> pod", "target: pod\n", "pod"},
		// A pod's box is its `from:`, the same key a vm names its template with (D-DEP-1), so `from:`
		// alone indicates no substrate and the entry stays a group; the `target:` a pod entry
		// carries is what makes it a pod.
		{"pod from with its target -> pod", "from: web\ntarget: pod\n", "pod"},
		{"from alone -> group", "from: web\n", "group"},
		// A deploy body carrying a KUBEVIRT cross-ref key (kubevirt:) is a deploy, not a
		// group — deployCrossRefKeys must include kubevirt, else this misclassifies as group.
		{"kubevirt cross-ref -> deploy", "kubevirt: base-vm\n", "deploy"},
		{"vm cross-ref -> deploy", "vm: base-vm\n", "deploy"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := deployDiscForEntity(mustYAMLNode(t, c.yaml)); got != c.want {
				t.Errorf("deployDiscForEntity(%q) = %q, want %q", c.yaml, got, c.want)
			}
		})
	}
}
