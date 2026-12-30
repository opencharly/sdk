package deploykit

import "github.com/opencharly/spec/spec"

// AuthoredInit returns the init system a box explicitly declares via `#Box.init`,
// or "" when it declares none (the auto-detect case).
//
// The field has been declared in the schema, generated into BoxYAML.Init and read
// by NOTHING: every ResolveInitSystem call site passed a hardcoded "" while the
// parameter was fully implemented with a correct fall-through, so authoring
// `init: systemd` on a box silently did nothing. This is the reader that makes the
// declaration load-bearing.
//
// Namespace-aware: boxName may be qualified, so the lookup goes through BoxOwner
// rather than indexing the config directly.
func AuthoredInit(cfg *spec.Config, boxName string) string {
	if cfg == nil {
		return ""
	}
	_, _, imgCfg, ok := BoxOwner(cfg, boxName)
	if !ok {
		return ""
	}
	return imgCfg.Init
}
