package deploykit

import (
	"strings"
	"testing"

	"github.com/opencharly/sdk/vmshared"
	"github.com/opencharly/spec/spec"
)

func TestGenerateQuadlet_PodMode_NoShmSize(t *testing.T) {
	cfg := QuadletConfig{
		BoxName:    "my-app",
		ImageRef:   "ghcr.io/opencharly/my-app:latest",
		Home:       "/home/user",
		PodName:    "charly-my-app",
		Security:   vmshared.SecurityConfig{ShmSize: "1g"},
		Entrypoint: []string{"sleep", "infinity"},
	}
	content := GenerateQuadlet(cfg)
	if strings.Contains(content, "ShmSize=") {
		t.Error("ShmSize must NOT be on container in pod mode (infra container owns /dev/shm)")
	}
}

func TestGenerateQuadlet_PodMode(t *testing.T) {
	cfg := QuadletConfig{
		BoxName:  "my-app",
		ImageRef: "ghcr.io/opencharly/my-app:latest",
		Home:     "/home/user",
		Ports:    []string{"443:18789"},
		Volumes: []VolumeMount{
			{VolumeName: "charly-my-app-data", ContainerPath: "/opt/data"},
		},
		BindAddress: "127.0.0.1",
		Network:     "charly",
		PodName:     "charly-my-app",
		Entrypoint:  []string{"supervisord", "-n", "-c", "/etc/supervisord.conf"},
	}

	content := GenerateQuadlet(cfg)

	// Should have Pod= directive
	if !strings.Contains(content, "Pod=charly-my-app.pod") {
		t.Error("missing Pod directive in pod mode")
	}

	// Should NOT have PublishPort (moved to pod)
	if strings.Contains(content, "PublishPort=") {
		t.Error("PublishPort should not be present in pod mode (ports go on the pod)")
	}

	// Should NOT have Network (pod handles networking)
	if strings.Contains(content, "Network=") {
		t.Error("Network should not be present in pod mode (pod handles networking)")
	}

	// Should still have volumes and other directives
	if !strings.Contains(content, "Volume=charly-my-app-data:/opt/data") {
		t.Error("missing volume in pod mode")
	}
}

func TestGenerateQuadlet_NonPodMode(t *testing.T) {
	cfg := QuadletConfig{
		BoxName:     "my-app",
		ImageRef:    "ghcr.io/opencharly/my-app:latest",
		Home:        "/home/user",
		Ports:       []string{"443:18789"},
		BindAddress: "127.0.0.1",
		Network:     "charly",
		Entrypoint:  []string{"sleep", "infinity"},
	}

	content := GenerateQuadlet(cfg)

	// Should NOT have Pod= directive
	if strings.Contains(content, "Pod=") {
		t.Error("Pod should not be present in non-pod mode")
	}

	// Should have PublishPort
	if !strings.Contains(content, "PublishPort=") {
		t.Error("missing PublishPort in non-pod mode")
	}

	// Should have Network
	if !strings.Contains(content, "Network=charly") {
		t.Error("missing Network in non-pod mode")
	}
}

func TestGenerateQuadlet_HostTunnelWithSidecar(t *testing.T) {
	// Host-based tailscale serve should be present EVEN when a sidecar exists.
	// The host tunnel handles port exposure on the host's tailnet;
	// the sidecar handles exit node routing — they are independent.
	cfg := QuadletConfig{
		BoxName:     "my-app",
		ImageRef:    "ghcr.io/opencharly/my-app:latest",
		Home:        "/home/user",
		Ports:       []string{"443:18789"},
		BindAddress: "127.0.0.1",
		PodName:     "charly-my-app",
		Entrypoint:  []string{"sleep", "infinity"},
		Tunnel: &spec.TunnelConfig{
			Provider: "tailscale",
			Ports: []spec.TunnelPort{
				{Port: 443, Protocol: "http", Public: false},
			},
		},
		Sidecar: []ResolvedSidecar{
			{Name: "tailscale", Image: "ts:latest"},
		},
	}

	content := GenerateQuadlet(cfg)

	// Host tunnel commands MUST be present (dual networking)
	if !strings.Contains(content, "ExecStartPost=tailscale serve") {
		t.Error("host tailscale serve should be present even with sidecar (dual networking)")
	}
	if !strings.Contains(content, "ExecStopPost=-tailscale serve") {
		t.Error("host tailscale serve cleanup should be present")
	}
}
