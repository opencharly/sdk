package kit

import (
	"fmt"
	"hash/fnv"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/opencharly/spec/spec"
)

// publish.go — the ONE publication resolver (DESIGN D-PUB-1..3). A deployment publishes the
// endpoints its box provides, by name; each publication realizes to one host port:
//
//   - a pinned port is that port;
//   - an absent port is DERIVED: the deployment's identity and the endpoint's name hashed into
//     the local document's port_range, probed in order on a collision — stable across
//     realizations, and reused from the deployment's prior record when that is still its own;
//   - `auto` is a free port of port_range leased at this realization, never a port another
//     deployment's pinned or derived publication names.
//
// Endpoints that share a guest port and transport share one publication (D-VAL-13). A host port
// two deployments would hold at one address is refused, naming both (D-PUB-2).

// PublishInput is everything one deployment's publications are resolved from.
type PublishInput struct {
	// Identity is the deployment's D-NEST-4 identity; a derived port is a function of it.
	Identity string
	// Publish is the deployment's `publish:` after the defaults chain (§14.5).
	Publish map[string]spec.Publication
	// Endpoints are the endpoints the deployment's box provides (D-CAP-8).
	Endpoints map[string]spec.Endpoint
	// Prior is the deployment's own publication record from state, if any (D-DEP-5).
	Prior map[string]spec.PublicationRecord
	// Range is the local document's port_range.
	Range spec.PortRange
	// Held names each host port other deployments hold, with the holder (D-PUB-2).
	Held map[int]string
	// Reserved holds every port another deployment's pinned or derived publication names, so an
	// `auto` lease never takes a default port (D-PUB-3).
	Reserved map[int]bool
	// Free reports whether a host port can be bound at an address now.
	Free func(address string, port int) bool
}

// DerivedPort is the first candidate port D-PUB-3 derives for one endpoint of one deployment.
func DerivedPort(identity, endpoint string, r spec.PortRange) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(identity + "\x00" + endpoint))
	span := uint32(r.To - r.From + 1)
	return r.From + int(h.Sum32()%span)
}

type pubGroup struct {
	key   string   // "port/transport" of the shared guest address
	names []string // the endpoint names publishing it, sorted
	pub   spec.Publication
}

// ResolvePublications realizes a deployment's publications, keyed by endpoint name.
func ResolvePublications(in PublishInput) (map[string]spec.PublicationRecord, error) {
	if len(in.Publish) == 0 {
		return nil, nil
	}
	if in.Range.From <= 0 || in.Range.To < in.Range.From {
		return nil, fmt.Errorf("%s: port_range %d-%d is not a valid range", in.Identity, in.Range.From, in.Range.To)
	}
	free := in.Free
	if free == nil {
		free = func(string, int) bool { return true }
	}
	groups, err := groupPublications(in)
	if err != nil {
		return nil, err
	}
	taken := map[int]bool{}
	out := make(map[string]spec.PublicationRecord, len(in.Publish))
	for _, g := range groups {
		rec, err := resolveGroup(in, g, taken, free)
		if err != nil {
			return nil, err
		}
		taken[rec.Port] = true
		for _, n := range g.names {
			out[n] = rec
		}
	}
	return out, nil
}

// groupPublications joins the publications whose endpoints share a guest port and transport
// (D-VAL-13), refusing a group whose members ask for different host sides.
func groupPublications(in PublishInput) ([]pubGroup, error) {
	byKey := map[string]*pubGroup{}
	names := make([]string, 0, len(in.Publish))
	for n := range in.Publish {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		ep, ok := in.Endpoints[n]
		if !ok {
			return nil, fmt.Errorf("%s: publish %q names no endpoint the box provides (D-VAL-13)", in.Identity, n)
		}
		transport := ep.Transport
		if transport == "" {
			transport = "tcp"
		}
		key := fmt.Sprintf("%d/%s", ep.Port, transport)
		p := in.Publish[n]
		if p.Address == "" {
			p.Address = "127.0.0.1"
		}
		g, ok := byKey[key]
		if !ok {
			byKey[key] = &pubGroup{key: key, names: []string{n}, pub: p}
			continue
		}
		if g.pub.Address != p.Address || portKey(g.pub.Port) != portKey(p.Port) {
			return nil, fmt.Errorf("%s: endpoints %q and %q share guest port %s but publish it differently (D-VAL-13)", in.Identity, g.names[0], n, key)
		}
		g.names = append(g.names, n)
	}
	out := make([]pubGroup, 0, len(byKey))
	for _, g := range byKey {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].names[0] < out[j].names[0] })
	return out, nil
}

func resolveGroup(in PublishInput, g pubGroup, taken map[int]bool, free func(string, int) bool) (spec.PublicationRecord, error) {
	name := g.names[0]
	addr := g.pub.Address
	conflict := func(port int) error {
		return fmt.Errorf("%s: %s:%d for endpoint %q is already held by %s (D-PUB-2)", in.Identity, addr, port, name, in.Held[port])
	}
	switch {
	case g.pub.Port.IsDerived():
		return deriveGroup(in, addr, name, taken, free)
	case g.pub.Port.Pinned > 0:
		p := g.pub.Port.Pinned
		if _, held := in.Held[p]; held || taken[p] {
			return spec.PublicationRecord{}, conflict(p)
		}
		return spec.PublicationRecord{Address: addr, Port: p, Mode: "pinned"}, nil
	default:
		return leaseAuto(in, addr, name, taken, free)
	}
}

// portKey is a publication port's comparable form: "" derived, "auto", or the pinned number.
func portKey(p *spec.PublicationPort) string {
	switch {
	case p.IsDerived():
		return ""
	case p.Auto:
		return "auto"
	}
	return fmt.Sprint(p.Pinned)
}

func usable(in PublishInput, addr string, p int, taken map[int]bool, free func(string, int) bool) bool {
	_, held := in.Held[p]
	return !held && !taken[p] && free(addr, p)
}

// deriveGroup realizes an absent port: the prior derived record when it is still this
// deployment's, else the hash candidate, probed in order through port_range.
func deriveGroup(in PublishInput, addr, name string, taken map[int]bool, free func(string, int) bool) (spec.PublicationRecord, error) {
	if prior, ok := in.Prior[name]; ok && prior.Mode == "derived" && prior.Address == addr {
		if _, held := in.Held[prior.Port]; !held && !taken[prior.Port] {
			return prior, nil
		}
	}
	span := in.Range.To - in.Range.From + 1
	start := DerivedPort(in.Identity, name, in.Range)
	for i := 0; i < span; i++ {
		p := in.Range.From + (start-in.Range.From+i)%span
		if usable(in, addr, p, taken, free) {
			return spec.PublicationRecord{Address: addr, Port: p, Mode: "derived"}, nil
		}
	}
	return spec.PublicationRecord{}, fmt.Errorf("%s: no free port in port_range %d-%d for endpoint %q", in.Identity, in.Range.From, in.Range.To, name)
}

// leaseAuto realizes `auto`: a free port of port_range that no other deployment's pinned or
// derived publication names (D-PUB-3).
func leaseAuto(in PublishInput, addr, name string, taken map[int]bool, free func(string, int) bool) (spec.PublicationRecord, error) {
	for p := in.Range.From; p <= in.Range.To; p++ {
		if in.Reserved[p] {
			continue
		}
		if usable(in, addr, p, taken, free) {
			return spec.PublicationRecord{Address: addr, Port: p, Mode: "auto"}, nil
		}
	}
	return spec.PublicationRecord{}, fmt.Errorf("%s: no free, unreserved port in port_range %d-%d for `auto` endpoint %q", in.Identity, in.Range.From, in.Range.To, name)
}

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

// FreeTCP reports whether a host port can be bound at an address now: the resolver's Free probe.
func FreeTCP(address string, port int) bool {
	ln, err := net.Listen("tcp", net.JoinHostPort(address, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}
