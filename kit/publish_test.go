package kit

import (
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

var testRange = spec.PortRange{From: 40000, To: 40999}

func web8080() map[string]spec.Endpoint {
	return map[string]spec.Endpoint{"web": {Port: 8080, Transport: "tcp"}, "admin": {Port: 9090, Transport: "tcp"}}
}

// D-PUB-3: twenty deployments that all serve 8080 get distinct, stable derived ports.
func TestResolvePublications_DerivedDistinctAndStable(t *testing.T) {
	held := map[int]string{}
	seen := map[int]string{}
	for i := 0; i < 20; i++ {
		id := "web-" + string(rune('a'+i))
		in := PublishInput{Identity: id, Publish: map[string]spec.Publication{"web": {}}, Endpoints: web8080(), Range: testRange, Held: held}
		got, err := ResolvePublications(in)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		r := got["web"]
		if r.Mode != "derived" || r.Address != "127.0.0.1" || r.Port < testRange.From || r.Port > testRange.To {
			t.Fatalf("%s: got %+v", id, r)
		}
		if other, dup := seen[r.Port]; dup {
			t.Fatalf("%s and %s both got %d", id, other, r.Port)
		}
		seen[r.Port] = id
		held[r.Port] = id
		again, _ := ResolvePublications(PublishInput{Identity: id, Publish: in.Publish, Endpoints: web8080(), Range: testRange, Prior: got})
		if again["web"] != r {
			t.Fatalf("%s: re-realization moved %+v -> %+v", id, r, again["web"])
		}
	}
}

// D-PUB-2: a pinned port another deployment holds is refused, naming the holder.
func TestResolvePublications_PinnedConflictNamesHolder(t *testing.T) {
	in := PublishInput{Identity: "web-b", Endpoints: web8080(), Range: testRange,
		Publish: map[string]spec.Publication{"web": {Port: &spec.PublicationPort{Pinned: 41235}}},
		Held:    map[int]string{41235: "web-a"}}
	_, err := ResolvePublications(in)
	if err == nil || !strings.Contains(err.Error(), "web-a") || !strings.Contains(err.Error(), "41235") {
		t.Fatalf("want a conflict naming web-a and 41235, got %v", err)
	}
}

// D-PUB-3: `auto` never takes a reserved (pinned or derived) default port, even when it is free,
// and fails rather than take one when nothing else is left.
func TestResolvePublications_AutoNeverTakesADefault(t *testing.T) {
	tiny := spec.PortRange{From: 40000, To: 40002}
	in := PublishInput{Identity: "check-web", Endpoints: web8080(), Range: tiny,
		Publish:  map[string]spec.Publication{"web": {Port: &spec.PublicationPort{Auto: true}}},
		Reserved: map[int]bool{40000: true, 40001: true}}
	got, err := ResolvePublications(in)
	if err != nil || got["web"].Port != 40002 || got["web"].Mode != "auto" {
		t.Fatalf("want auto on 40002, got %+v %v", got, err)
	}
	in.Reserved[40002] = true
	if _, err := ResolvePublications(in); err == nil {
		t.Fatal("want an error when only reserved ports remain")
	}
}

// D-VAL-13: endpoints that share a guest port and transport share one publication; a publish key
// naming no provided endpoint is refused.
func TestResolvePublications_SharedGuestPortAndUnknownEndpoint(t *testing.T) {
	eps := map[string]spec.Endpoint{"ui": {Port: 8080, Transport: "tcp", Path: "/"}, "api": {Port: 8080, Transport: "tcp", Path: "/api"}}
	got, err := ResolvePublications(PublishInput{Identity: "app", Endpoints: eps, Range: testRange, Publish: map[string]spec.Publication{"ui": {}, "api": {}}})
	if err != nil || got["ui"] != got["api"] {
		t.Fatalf("want one shared publication, got %+v %v", got, err)
	}
	_, err = ResolvePublications(PublishInput{Identity: "app", Endpoints: eps, Range: testRange, Publish: map[string]spec.Publication{"ui": {Port: &spec.PublicationPort{Pinned: 41000}}, "api": {Port: &spec.PublicationPort{Pinned: 41001}}}})
	if err == nil {
		t.Fatal("want an error: one guest port published on two host ports")
	}
	if _, err := ResolvePublications(PublishInput{Identity: "app", Endpoints: eps, Range: testRange, Publish: map[string]spec.Publication{"nope": {}}}); err == nil {
		t.Fatal("want an error for a publish key naming no endpoint")
	}
}

// A derived candidate that cannot be bound is skipped in order (D-PUB-3's probe on collision).
func TestResolvePublications_DerivedProbesPastBusyPort(t *testing.T) {
	first := DerivedPort("web-a", "web", testRange)
	got, err := ResolvePublications(PublishInput{Identity: "web-a", Endpoints: web8080(), Range: testRange,
		Publish: map[string]spec.Publication{"web": {}}, Free: func(_ string, p int) bool { return p != first }})
	if err != nil || got["web"].Port == first {
		t.Fatalf("want a port other than the busy %d, got %+v %v", first, got, err)
	}
}

// PublishMappings renders one engine mapping per distinct guest port and transport, from the
// realized records — endpoints sharing a guest port share one mapping (D-VAL-13).
func TestPublishMappings(t *testing.T) {
	eps := map[string]spec.Endpoint{
		"ui": {Port: 8080, Transport: "tcp"}, "api": {Port: 8080, Transport: "tcp"},
		"rtp": {Port: 47998, Transport: "udp"}, "unpublished": {Port: 9000, Transport: "tcp"},
	}
	recs := map[string]spec.PublicationRecord{
		"ui":  {Address: "127.0.0.1", Port: 41235, Mode: "derived"},
		"api": {Address: "127.0.0.1", Port: 41235, Mode: "derived"},
		"rtp": {Address: "0.0.0.0", Port: 47998, Mode: "pinned"},
	}
	got := PublishMappings(eps, recs)
	want := []string{"0.0.0.0:47998:47998/udp", "127.0.0.1:41235:8080"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("PublishMappings = %v, want %v", got, want)
	}
}

// --publish is the CLI layer over `publish:`: a pinned port, `auto`, an empty value for a derived
// port, and an optional @address; anything else is refused.
func TestParsePublishFlags(t *testing.T) {
	got, err := ParsePublishFlags([]string{"web=41235", "api=auto", "ssh=", "rtp=47998@0.0.0.0"})
	if err != nil {
		t.Fatalf("ParsePublishFlags: %v", err)
	}
	if p := got["web"]; p.Port == nil || p.Port.Pinned != 41235 || p.Address != "127.0.0.1" {
		t.Errorf("web: %+v", p)
	}
	if p := got["api"]; p.Port == nil || !p.Port.Auto {
		t.Errorf("api: %+v", p)
	}
	if p := got["ssh"]; !p.Port.IsDerived() {
		t.Errorf("ssh: %+v", p)
	}
	if p := got["rtp"]; p.Port == nil || p.Port.Pinned != 47998 || p.Address != "0.0.0.0" {
		t.Errorf("rtp: %+v", p)
	}
	for _, bad := range []string{"web", "=8080", "web=any", "web=70000", "web=8080@"} {
		if _, err := ParsePublishFlags([]string{bad}); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}
