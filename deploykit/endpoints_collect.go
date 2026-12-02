package deploykit

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/opencharly/spec/spec"
)

// endpoints_collect.go — the box-ENDPOINTS aggregator. A box's endpoints are the endpoints its
// candies provide (`provide: {endpoint: …}`, DESIGN D-CAP-8), walked over the box's full candy
// chain. The one collected set feeds the ai.opencharly.endpoint label, the Containerfile EXPOSE
// directives and the publication resolver (D-PUB-1), so none of them can diverge.

// CollectBoxEndpoints returns a box's endpoints by name. Two candies providing one endpoint name
// with different definitions is an error naming both.
func CollectBoxEndpoints(cfg *spec.Config, layers map[string]CandyModel, boxName string) (map[string]spec.Endpoint, error) {
	names, err := BoxCandyChain(cfg, layers, boxName)
	if err != nil {
		return nil, err
	}
	out := map[string]spec.Endpoint{}
	from := map[string]string{}
	for _, candyName := range names {
		layer, ok := layers[candyName]
		if !ok {
			continue
		}
		for name, ep := range layer.Endpoint() {
			if prev, dup := out[name]; dup {
				if prev != ep {
					return nil, fmt.Errorf("box %s: endpoint %q is provided differently by candies %s and %s", boxName, name, from[name], candyName)
				}
				continue
			}
			out[name] = ep
			from[name] = candyName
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
