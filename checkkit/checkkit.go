// Package checkkit — the SHARED check-drive pieces every check-driving plugin
// (plugin-check, plugin-pipeline, ...) consumes: the CheckEnv snapshot a
// check-driving plugin sends with a verb call, and the ADE agent-check grader.
// One home (R3): the pieces were plugin-local in plugin-check; they belong in the
// SDK so any plugin drives the org's check machinery identically.
package checkkit

import (
	"context"

	"github.com/opencharly/sdk/stepkit"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// SnapshotCheckEnv builds the wire CheckEnv snapshot from the runner's state.
func SnapshotCheckEnv(kr *stepkit.Runner) spec.CheckEnv {
	if kr == nil {
		return spec.CheckEnv{Mode: "live"}
	}

	return spec.CheckEnv{
		Mode:       "live",
		Box:        kr.Box(),
		Instance:   kr.Instance(),
		Distros:    kr.Distros(),
		VenueKind:  venueKindOf(kr),
		MCPProvide: kr.MCPProvide(),
		CandyDirs:  kr.CandyDirs(),
	}
}

func venueKindOf(kr *stepkit.Runner) string {
	if de, ok := kr.Exec().(spec.DeployExecutor); ok {
		if d := specexec.DescriptorFromExecutor(de); d.Kind != "" {
			return d.Kind
		}
	}
	return ""
}

// AdeGrader grades an agent-check step's prose against the venue evidence via
// the caller's agent runtime (the ADE contract: the live agent decides pass/fail).
type AdeGrader func(ctx context.Context, prose string) (bool, string)
