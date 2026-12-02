package deploykit

import "github.com/opencharly/spec/spec"

// tunnel_resolve.go — re-export forwarder for the tunnel-config RESOLUTION transform, homed in
// spec. TunnelConfigFromMetadata(meta, published) resolves a tunnel over the box's endpoints and
// the deployment's realized publications (D-PUB-1): each scope port names a guest endpoint port
// and its backend is that endpoint's published host port. deploykit's callers reference
// deploykit.TunnelConfigFromMetadata unchanged.
var (
	// TunnelConfigFromMetadata creates a TunnelConfig from a box's endpoints and its deployment's publications.
	TunnelConfigFromMetadata = spec.TunnelConfigFromMetadata
)
