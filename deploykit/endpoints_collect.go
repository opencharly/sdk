package deploykit

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"

	"github.com/opencharly/spec/spec"
)

// endpoints_collect.go — the box-ENDPOINTS aggregator. A box's endpoints are the endpoints its
// candies provide (`provide: {endpoint: …}`, DESIGN D-CAP-8), walked over the box's full candy
// chain. The one collected set feeds the ai.opencharly.endpoint label, the Containerfile EXPOSE
// directives and the publication resolver (D-PUB-1), so none of them can diverge.

// EndpointConflictError is two endpoints of one box that cannot both be served: one name with two
// definitions, or two names with one address (D-VAL-15). It is an authoring error every consumer
// surfaces, and the ONLY collection error that fails a consumer: a candy-chain walk error (an
// unknown candy, a cycle) leaves the aggregate empty like every other chain collector, so
// plugin-box's validation reports it with its own wording.
type EndpointConflictError struct {
	Box string
	// Endpoint is the name, and Other the second name with its address; empty when the two
	// definitions have one name.
	Endpoint, Other string
	// First and Second are the candies that provide them.
	First, Second string
}

func (e *EndpointConflictError) Error() string {
	if e.Other != "" {
		return fmt.Sprintf("box %s: endpoint %q of candy %s and endpoint %q of candy %s have the same address; give one another port, protocol, path or host (D-VAL-15)", e.Box, e.Endpoint, e.First, e.Other, e.Second)
	}
	return fmt.Sprintf("box %s: endpoint %q is provided differently by candies %s and %s", e.Box, e.Endpoint, e.First, e.Second)
}

// IsEndpointConflict reports whether err is (or wraps) an EndpointConflictError.
func IsEndpointConflict(err error) bool {
	var c *EndpointConflictError
	return errors.As(err, &c)
}

// CollectBoxEndpoints returns a box's endpoints by name, or an *EndpointConflictError. An endpoint
// is its address and nothing else (D-CAP-8), so equal values are equal addresses.
func CollectBoxEndpoints(cfg *spec.Config, layers map[string]CandyModel, boxName string) (map[string]spec.Endpoint, error) {
	names, err := BoxCandyChain(cfg, layers, boxName)
	if err != nil {
		return nil, err
	}
	out := map[string]spec.Endpoint{}
	from := map[string]string{}
	at := map[spec.Endpoint]string{}
	for _, candyName := range names {
		layer, ok := layers[candyName]
		if !ok {
			continue
		}
		provided := layer.Endpoint()
		for _, name := range slices.Sorted(maps.Keys(provided)) {
			ep := provided[name]
			if prev, dup := out[name]; dup {
				if prev != ep {
					return nil, &EndpointConflictError{Box: boxName, Endpoint: name, First: from[name], Second: candyName}
				}
				continue
			}
			if other, taken := at[ep]; taken {
				return nil, &EndpointConflictError{Box: boxName, Endpoint: other, Other: name, First: from[other], Second: candyName}
			}
			out[name], from[name], at[ep] = ep, candyName, name
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ExposePorts is the sorted, deduplicated EXPOSE form of a box's endpoints: the guest port, with
// a "/udp" suffix for a udp transport.
func ExposePorts(endpoints map[string]spec.Endpoint) []string {
	type key struct {
		port int
		udp  bool
	}
	seen := map[key]bool{}
	var keys []key
	for _, ep := range endpoints {
		if ep.Port <= 0 {
			continue
		}
		k := key{port: int(ep.Port), udp: ep.Transport == "udp"}
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].port != keys[j].port {
			return keys[i].port < keys[j].port
		}
		return !keys[i].udp && keys[j].udp
	})
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		s := strconv.Itoa(k.port)
		if k.udp {
			s += "/udp"
		}
		out = append(out, s)
	}
	return out
}
