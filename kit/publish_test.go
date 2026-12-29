package kit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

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
