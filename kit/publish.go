package kit

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/opencharly/spec/spec"
)

// publish.go — what a deployment publishes, read from a command line and written for a container
// engine. Core chooses every host port and gives a driver the numbers (D-DEF-3, D-PUB-3), so nothing
// here chooses one.

// PublishMappings renders a deployment's realized publications as engine publish mappings
// (`<address>:<host>:<guest>[/udp]`), one per distinct guest port and transport, sorted — the ONE
// emitter form every container driver (quadlet PublishPort=, `run -p`) writes.
func PublishMappings(endpoints map[string]spec.Endpoint, records map[string]spec.PublicationRecord) []string {
	seen := map[string]bool{}
	var out []string
	for name, rec := range records {
		ep, ok := endpoints[name]
		if !ok || ep.Port <= 0 {
			continue
		}
		m := fmt.Sprintf("%s:%d:%d", rec.Address, rec.Port, ep.Port)
		if ep.Transport == "udp" {
			m += "/udp"
		}
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return out
}

// ParsePublishFlags parses `--publish <endpoint>=<port|auto>[@<address>]` values into
// publications: the CLI layer of the D-DEF chain over a deployment's `publish:`. `<endpoint>=`
// with nothing after it asks for a derived port.
func ParsePublishFlags(values []string) (map[string]spec.Publication, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make(map[string]spec.Publication, len(values))
	for _, v := range values {
		name, rest, ok := strings.Cut(v, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("--publish %q: want <endpoint>=<port|auto>[@<address>]", v)
		}
		pub := spec.Publication{Address: "127.0.0.1"}
		if port, addr, hasAddr := strings.Cut(rest, "@"); hasAddr {
			if addr == "" {
				return nil, fmt.Errorf("--publish %q: empty address", v)
			}
			pub.Address, rest = addr, port
		}
		if rest != "" {
			var pp spec.PublicationPort
			if err := pp.UnmarshalJSON([]byte(strconv.Quote(rest))); err != nil {
				return nil, fmt.Errorf("--publish %q: %w", v, err)
			}
			pub.Port = &pp
		}
		out[name] = pub
	}
	return out, nil
}
