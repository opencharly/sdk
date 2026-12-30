package deploykit

import (
	"strconv"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// TestRewriteServerPorts covers the k3s kubeconfig server-rewrite: the retrieved
// kubeconfig's guest-local k3s port (6443) must map to the VM's auto-allocated
// host-forwarded port (here 45000, representative) so host-side kubectl reaches the
// in-guest API. Without it kubectl dials 127.0.0.1:6443 → connection refused.
// Moved from charly/k3s_post_test.go (Cutover B unit 5, P13-KERNEL-B).
func TestRewriteServerPorts(t *testing.T) {
	in := "clusters:\n- cluster:\n    server: https://127.0.0.1:6443\n  name: default\n"
	out := RewriteServerPorts(in, map[string]string{"6443": "45000"})
	if !strings.Contains(out, "server: https://127.0.0.1:45000") {
		t.Errorf("server not rewritten to the forwarded port 45000:\n%s", out)
	}
	if strings.Contains(out, ":6443") {
		t.Errorf("guest port 6443 still present after rewrite:\n%s", out)
	}
}

// TestRewriteServerPorts_NoMappingNoChange leaves the config untouched when no forward
// maps the server's port.
func TestRewriteServerPorts_NoMappingNoChange(t *testing.T) {
	in := "    server: https://10.0.0.5:6443\n"
	if out := RewriteServerPorts(in, map[string]string{"5900": "15900"}); out != in {
		t.Errorf("unrelated forward changed the config: %q", out)
	}
}

// TestPublishedGuestPorts: a deployment's published guest ports are its publication records
// joined with the endpoints it provides — its own `provide: endpoint` entries plus the guest's
// ssh. A record naming no known endpoint is skipped; nothing published is nil. The k3s kubeconfig
// rewrite (plugin-kube) and the VM HOST_PORT:<guest> check vars (plugin-check) both read this.
func TestPublishedGuestPorts(t *testing.T) {
	// The authored node provides the endpoint; the per-host entry carries the realized records.
	var authored, state spec.DeployNode
	if err := yaml.Unmarshal([]byte("provide:\n  endpoint:\n    k8s-api: {port: 6443, transport: tcp}\n"), &authored); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	if err := yaml.Unmarshal([]byte("publication:\n  ssh: {address: 127.0.0.1, port: 41022, mode: derived}\n  k8s-api: {address: 127.0.0.1, port: 41443, mode: auto}\n  ghost: {address: 127.0.0.1, port: 41999, mode: pinned}\n"), &state); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	got, err := PublishedGuestPorts(state.Publication, authored.Provide)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["22"] != 41022 || got["6443"] != 41443 {
		t.Fatalf("PublishedGuestPorts = %v, want 22→41022 and 6443→41443", got)
	}
	if none, err := PublishedGuestPorts(nil, authored.Provide); none != nil || err != nil {
		t.Fatalf("nothing published = %v, %v, want nil", none, err)
	}
	if _, err := PublishedGuestPorts(state.Publication, spec.Provide{"endpoint": map[string]any{"web": map[string]any{"port": "none"}}}); err == nil || !strings.Contains(err.Error(), "provide: endpoint: ") {
		t.Fatalf("an endpoint whose port is no number: %v", err)
	}
	// The k3s kubeconfig rewrite composes with it: guest 6443 → the published host port.
	m := map[string]string{}
	for g, h := range got {
		m[g] = strconv.Itoa(h)
	}
	if out := RewriteServerPorts("    server: https://127.0.0.1:6443\n", m); out != "    server: https://127.0.0.1:41443\n" {
		t.Fatalf("RewriteServerPorts over the published ports = %q", out)
	}
}
