package deploykit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// DeploymentPublish (D-PUB-1, D-DEF-3 layer 1): an empty resolved map publishes nothing —
// "publish every provided endpoint" is DESIGN's `publish: {default: {}}`, which charly's linker
// expands over the declared endpoints (D-DEF-6) — and exactly what the map names is published,
// the CLI layer winning per entry. One rule for every kind.
func TestDeploymentPublish(t *testing.T) {
	// A deployment that names nothing has an empty resolved map: it publishes nothing.
	if got := DeploymentPublish(nil, nil); len(got) != 0 {
		t.Fatalf("nothing named: got %+v, want an empty publication map", got)
	}
	// The box-default resolved map: `publish: {default: {}}` over a box providing `page`
	// reaches the plugin as {"page": {}} (charly's linker, D-DEF-6), so it publishes page.
	page := map[string]spec.Publication{"page": {}}
	if got := DeploymentPublish(page, nil); len(got) != 1 {
		t.Fatalf("box-default resolved page: got %+v, want page published", got)
	}
	authored := map[string]spec.Publication{"web": {Address: "127.0.0.1", Port: &spec.PublicationPort{Pinned: 19000}}}
	cli := map[string]spec.Publication{"web": {Address: "127.0.0.1", Port: &spec.PublicationPort{Auto: true}}}
	if got := DeploymentPublish(authored, nil); len(got) != 1 || got["web"].Port.Pinned != 19000 {
		t.Fatalf("authored only: got %+v", got)
	}
	if got := DeploymentPublish(authored, cli); len(got) != 1 || !got["web"].Port.Auto {
		t.Fatalf("authored + cli: got %+v, want the CLI's auto to win", got)
	}
}
