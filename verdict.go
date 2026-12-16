package sdk

import (
	"strings"

	"github.com/opencharly/spec/spec"
)

// Preview truncates a string to 400 chars (adding an ellipsis) for a verb's error messages.
func Preview(s string) string {
	s = strings.TrimSpace(s)
	const max = 400
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// Observation is the observation of a live verb that ran a command: what it printed, or exit 1
// with the error on stderr. When artifact is true the artifact validators of the verb's input run
// too. The step's matchers are not applied here; the runner applies them (D-ROLE-5). The verb
// serving the `check` row returns it as the row's #CheckOutput payload.
func Observation(out string, runErr error, step *spec.Step, artifact bool) spec.CheckOutput {
	observed := spec.CheckOutput{Stdout: out}
	if runErr == nil && artifact {
		runErr = RunArtifactValidators(step)
	}
	if runErr != nil {
		observed.ExitStatus, observed.Stderr = 1, runErr.Error()
	}
	return observed
}
