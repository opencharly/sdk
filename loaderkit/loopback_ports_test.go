package loaderkit

import (
	"slices"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestLoopbackPortsAreTheRelayedOnes: the relay is derived from `listen: loopback` (D-CAP-9) — an
// endpoint without it listens on the interface itself and is never relayed.
func TestLoopbackPortsAreTheRelayedOnes(t *testing.T) {
	_, v, _ := scanFromParsed("c", t.TempDir(), &spec.CandyYAML{Provide: &spec.Provide{Endpoint: map[string]struct {
		Port      spec.Port     `yaml:"port,omitempty" json:"port"`
		Transport string        `yaml:"transport,omitempty" json:"transport"`
		Protocol  string        `yaml:"protocol,omitempty" json:"protocol,omitempty"`
		Path      spec.AbsPath  `yaml:"path,omitempty" json:"path,omitempty"`
		Host      spec.Hostname `yaml:"host,omitempty" json:"host,omitempty"`
		Listen    string        `yaml:"listen,omitempty" json:"listen,omitempty"`
	}{
		"web":   {Port: 9000, Listen: "loopback"},
		"api":   {Port: 8000, Listen: "loopback"},
		"other": {Port: 7000},
		"dns":   {Port: 8000, Transport: "udp", Listen: "loopback"},
	}}})
	want := []spec.RelayPort{{Port: 8000, Transport: "tcp"}, {Port: 8000, Transport: "udp"}, {Port: 9000, Transport: "tcp"}}
	if !slices.Equal(v.PortRelayPorts, want) {
		t.Fatalf("relayed ports = %v, want %v", v.PortRelayPorts, want)
	}
}
