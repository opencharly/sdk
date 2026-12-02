package kit

import (
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"

	"github.com/opencharly/spec/container"
	"github.com/opencharly/spec/spec"
)

// PortConflict describes a host port that is already in use.
type PortConflict struct {
	HostPort  int
	ContPort  int
	Owner     string // container name, or "unknown"
	OwnerType string // "charly-container", "container", "host-process"
}

// The pure podman port-mapping PARSE/FORMAT value-vocabulary — the ParsedPortMapping value
// type + ParsePortMapping / FormatPortMapping / StripPortSuffix — now lives in spec (#55
// value-type consolidation; stdlib-only, no mechanism dependency, in-process only, so it is
// a plain spec Go value, not a wire type). These forwarders keep kit's own host-coupled port
// helpers (ParseHostPort / CheckPortAvailability / …)
// + the deploy candies compiling against kit.* unchanged.
type ParsedPortMapping = spec.ParsedPortMapping

var (
	StripPortSuffix   = spec.StripPortSuffix
	ParsePortMapping  = spec.ParsePortMapping
	FormatPortMapping = spec.FormatPortMapping
)

// ParseHostPort extracts the host port from a mapping. Accepts every form
// ParsePortMapping does, including the IP:H:C bind-address form.
func ParseHostPort(mapping string) (int, error) {
	p, ok := ParsePortMapping(mapping)
	if !ok {
		return 0, fmt.Errorf("invalid port mapping %q", mapping)
	}
	return p.Host, nil
}

// ParseContainerPort extracts the container port from a mapping. Accepts every
// form ParsePortMapping does, including the IP:H:C bind-address form.
func ParseContainerPort(mapping string) (int, error) {
	p, ok := ParsePortMapping(mapping)
	if !ok {
		return 0, fmt.Errorf("invalid port mapping %q", mapping)
	}
	return p.Container, nil
}

// CheckPortAvailability tests whether each host port can be bound.
// Returns a list of conflicts for ports that are already in use.
// Detects /udp suffix and uses UDP bind check accordingly.
func CheckPortAvailability(ports []string, bindAddr string, engine string) []PortConflict {
	var conflicts []PortConflict
	for _, mapping := range ports {
		hostPort, err := ParseHostPort(mapping)
		if err != nil {
			continue
		}
		contPort, _ := ParseContainerPort(mapping)

		addr := fmt.Sprintf("%s:%d", bindAddr, hostPort)

		if strings.HasSuffix(mapping, "/udp") {
			conn, err := net.ListenPacket("udp", addr)
			if err != nil {
				owner, ownerType := FindPortOwner(hostPort, engine)
				conflicts = append(conflicts, PortConflict{
					HostPort:  hostPort,
					ContPort:  contPort,
					Owner:     owner,
					OwnerType: ownerType,
				})
			} else {
				_ = conn.Close()
			}
		} else {
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				owner, ownerType := FindPortOwner(hostPort, engine)
				conflicts = append(conflicts, PortConflict{
					HostPort:  hostPort,
					ContPort:  contPort,
					Owner:     owner,
					OwnerType: ownerType,
				})
			} else {
				_ = ln.Close()
			}
		}
	}
	return conflicts
}

// FindPortOwner checks running containers to identify what is using a port.
func FindPortOwner(port int, engine string) (owner string, ownerType string) {
	binary := EngineBinary(engine)
	portStr := strconv.Itoa(port)

	cmd := exec.Command(binary, "ps", "--format", "{{.Names}} {{.Ports}}")
	out, err := cmd.Output()
	if err != nil {
		return "unknown", "host-process"
	}

	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, ":"+portStr+"->") || strings.Contains(line, ":"+portStr+"/") {
			name := strings.Fields(line)[0]
			if strings.HasPrefix(name, "charly-") {
				return name, "charly-container"
			}
			return name, "container"
		}
	}
	return "unknown", "host-process"
}

// FormatPortConflicts produces a user-friendly error message with remediation suggestions.
func FormatPortConflicts(conflicts []PortConflict, image string) string {
	var b strings.Builder
	for _, c := range conflicts {
		fmt.Fprintf(&b, "\n  Port %d is in use", c.HostPort)
		if c.Owner != "unknown" {
			fmt.Fprintf(&b, " by container %q", c.Owner)
		}
		b.WriteString("\n")

		switch c.OwnerType {
		case "charly-container":
			// Extract image name from "charly-<image>" or "charly-<image>-<instance>"
			charlyImage := strings.TrimPrefix(c.Owner, "charly-")
			fmt.Fprintf(&b, "    Fix: charly stop %s\n", charlyImage)
		case "container":
			fmt.Fprintf(&b, "    Fix: podman stop %s\n", c.Owner)
		default:
			fmt.Fprintf(&b, "    Fix: find and stop the process using port %d\n", c.HostPort)
		}

		fmt.Fprintf(&b, "    Or publish guest port %d elsewhere: --publish <endpoint>=<port>, or omit the port to derive a free one (D-PUB-3)\n", c.ContPort)
	}
	return b.String()
}

// ParsePublishedPort RELOCATED to the spec fabric slice github.com/opencharly/spec/container
// (#55 CHECK-ENGINE cone Option A — a pure `podman port` output parser, the slice's charter),
// re-exported here so kit.ParsePublishedPort call sites are untouched.
var ParsePublishedPort = container.ParsePublishedPort
