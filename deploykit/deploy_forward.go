package deploykit

// deploy_forward.go — a deployment's published guest ports + kubeconfig server-URL rewriting,
// moved from charly/k3s_post.go (Cutover B unit 5, P13-KERNEL-B). Both functions are pure: no
// loader, no registry, no I/O — they only transform already-resolved data (a deploy node's
// realized publication records, or kubeconfig text plus a guest->host port map). The LoadUnified-coupled orchestration around them — resolving
// which VM entity/deploy a forward belongs to, reading the persisted
// allocation from the deploy-config ledger, deciding whether a deploy is a
// k3s-server deploy at all — stays host-side in charly/k3s_post.go:
// LoadUnified/materialize is K1-permanent core (the K1-spike finding stands,
// R-E2), so no further enabler moves that orchestration here.

import (
	"fmt"
	"maps"
	"regexp"
	"strconv"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

// k3sServerURLRe matches an `https://<host>:<port>` server URL in a kubeconfig.
var k3sServerURLRe = regexp.MustCompile(`(https?://)([^:/\s]+):(\d+)`)

// RewriteServerPorts rewrites every `https://<host>:<guestPort>` in data to
// `https://127.0.0.1:<hostPort>` for each guest->host mapping (the QEMU
// user-mode forward lives on the host loopback). Pure; unit-tested.
func RewriteServerPorts(data string, guestToHost map[string]string) string {
	return k3sServerURLRe.ReplaceAllStringFunc(data, func(m string) string {
		p := k3sServerURLRe.FindStringSubmatch(m)
		if hport, ok := guestToHost[p[3]]; ok && hport != p[3] {
			return p[1] + "127.0.0.1:" + hport
		}
		return m
	})
}

// PublishedGuestPorts maps each guest port a deployment publishes to its realized host port
// (DESIGN D-PUB-3): its `publication` records — realized STATE, read from the per-host entry —
// joined with the endpoints it provides, read from the AUTHORED node: its own `provide:
// {endpoint: …}` entries (a vm composes no candy chain, D-CAP-3) plus the guest's `ssh`
// (kit.VmSshEndpoint). The two come from different places, so the caller passes both. A record
// naming no known endpoint is skipped; nil when nothing is published. Keys are guest ports as
// strings, the form RewriteServerPorts and the `HOST_PORT:<guest>` check vars take. Pure.
func PublishedGuestPorts(publication map[string]spec.PublicationRecord, provide spec.Provide) (map[string]int, error) {
	if len(publication) == 0 {
		return nil, nil
	}
	eps := map[string]spec.Endpoint{"ssh": kit.VmSshEndpoint}
	provided, err := rawbody.Entries[spec.Endpoint](provide, "endpoint")
	if err != nil {
		return nil, fmt.Errorf("provide: %w", err)
	}
	maps.Copy(eps, provided)
	out := map[string]int{}
	for name, rec := range publication {
		if ep, ok := eps[name]; ok && ep.Port > 0 && rec.Port > 0 {
			out[strconv.Itoa(int(ep.Port))] = rec.Port
		}
	}
	return out, nil
}
