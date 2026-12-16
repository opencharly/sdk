package sdk

// ops.go — re-export of the EphemeralPanicMarker, relocated to
// github.com/opencharly/spec/ops (#55 import-purity). The operation selectors of the former
// per-class Invoke dispatch are gone with that dispatch: the one method-table service names its
// rows directly (spec/proto).

import (
	"github.com/opencharly/spec/ops"
)

// EphemeralPanicMarker prefixes an error converted from a RECOVERED PANIC inside the ephemeral
// register/teardown work (RCA #5).
const EphemeralPanicMarker = ops.EphemeralPanicMarker
