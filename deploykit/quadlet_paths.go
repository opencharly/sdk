package deploykit

import (
	"github.com/opencharly/spec/spec"
)

// quadlet_paths.go — the quadlet/service FILENAME helpers this package's call sites use. Their
// single source is spec/spec/quadlet_names.go (one copy on spec, C4), re-exported here so existing
// deploykit.QuadletFilename / deploykit.ServiceName… call sites are untouched. The on-disk PATH
// helpers and host existence probes — QuadletDir / SystemdUserDir / QuadletExists[Instance] —
// live on spec only; a consumer reaches them through spec or sdk/kit, never by importing this
// package (importing it drags the build drive into a caller that only wants a directory).
// Distinct from this package's OWN quadlet.go (the config-WRITE MECHANISM — GenerateQuadlet + its
// emitters).

var (
	QuadletFilename         = spec.QuadletFilename
	QuadletFilenameInstance = spec.QuadletFilenameInstance
	ServiceName             = spec.ServiceName
	ServiceNameInstance     = spec.ServiceNameInstance
)
