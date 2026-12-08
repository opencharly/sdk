package deploykit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// A local document that sets no port_range takes DESIGN's default (D-PUB-3, opencharly/
// opencharly#1412): an unpinned publication derives a port inside 40000-49999 instead of being
// refused; a document's own range wins; an invalid one is still refused.
func TestResolveDeployPublications_EffectivePortRange(t *testing.T) {
	pub := map[string]spec.Publication{"http": {Address: "127.0.0.1"}}
	eps := map[string]spec.Endpoint{"http": {Port: 8080, Transport: "tcp"}}

	got, err := ResolveDeployPublications(&DeployConfig{Deploy: map[string]DeployNode{}}, "web", pub, eps)
	if err != nil {
		t.Fatalf("no port_range: want DESIGN's default to apply, got %v", err)
	}
	if p := got["http"].Port; p < 40000 || p > 49999 || got["http"].Mode != "derived" {
		t.Fatalf("no port_range: got %+v, want a derived port in 40000-49999", got["http"])
	}

	own := spec.PortRange{From: 51000, To: 51009}
	got, err = ResolveDeployPublications(&DeployConfig{Deploy: map[string]DeployNode{}, PortRange: &own}, "web", pub, eps)
	if err != nil || got["http"].Port < 51000 || got["http"].Port > 51009 {
		t.Fatalf("own port_range: got %+v %v, want a port in 51000-51009", got["http"], err)
	}

	bad := spec.PortRange{From: 52000, To: 51000}
	if _, err := ResolveDeployPublications(&DeployConfig{Deploy: map[string]DeployNode{}, PortRange: &bad}, "web", pub, eps); err == nil {
		t.Fatal("an out-of-order port_range must be refused")
	}
}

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

// A nil deploy config (no readable local document) never panics: it resolves from DESIGN's
// default port_range like a document that sets none (D-PUB-3) — the nil-deref guard the deleted
// TestVmSshPublication_NoStateRefusesWithoutPanic held, now a resolution instead of a refusal.
func TestResolveDeployPublications_NilConfig(t *testing.T) {
	got, err := ResolveDeployPublications(nil, "web", map[string]spec.Publication{"http": {Address: "127.0.0.1"}}, map[string]spec.Endpoint{"http": {Port: 8080}})
	if err != nil {
		t.Fatalf("nil config: %v", err)
	}
	rec := got["http"]
	def := spec.DefaultPortRange
	if rec.Port < def.From || rec.Port > def.To || rec.Address != "127.0.0.1" {
		t.Fatalf("nil config: record %+v, want a port in %d-%d on 127.0.0.1", rec, def.From, def.To)
	}
}
