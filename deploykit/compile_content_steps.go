package deploykit

import (
	"fmt"
	"maps"
	"slices"

	"github.com/opencharly/spec/spec"
)

// compile_content_steps.go — a candy's own content in the IR: one file step per `file:` entry
// (D-IR-4), then its `run:` steps in authored order.

// CompileFileSteps returns one FileStep per `file:` entry, by destination path, so a plan is
// the same for the same candy and a directory is placed before what lies under it.
func CompileFileSteps(layer CandyModel) []InstallStep {
	files := layer.File()
	out := make([]InstallStep, 0, len(files))
	for _, dest := range slices.Sorted(maps.Keys(files)) {
		out = append(out, &FileStep{Dest: dest, File: files[dest], CandyName: layer.GetName(), CandyDir: layer.GetSourceDir()})
	}
	return out
}

// CompileRunSteps returns one RunStep per `run:` step, carrying the candy's `var:` for a
// venue whose shell has no other source of it.
func CompileRunSteps(layer CandyModel, img *ResolvedBox) ([]InstallStep, error) {
	var out []InstallStep
	for i := range layer.Steps() {
		step := &layer.Steps()[i]
		if kw, err := step.StepKind(); err != nil || kw != KwRun {
			continue
		}
		if err := unappliedRunStep(layer.GetName(), step); err != nil {
			return nil, err
		}
		userDir, _ := ResolveUserSpec(step.RunAs, img)
		out = append(out, &RunStep{
			Step:         step,
			CandyName:    layer.GetName(),
			CandyDir:     layer.GetSourceDir(),
			CtxPath:      layer.GetSourceDir(),
			ResolvedUser: userDir,
			CandyVars:    maps.Clone(layer.Vars()),
			Distros:      img.Tags,
		})
	}
	return out, nil
}

// unappliedRunStep refuses a run step the venue walk cannot apply, rather than running it as
// something else (D-LAW-5): rendering a document is not implemented yet (opencharly/sdk#868).
func unappliedRunStep(candy string, step *spec.Step) error {
	if step.Render != nil {
		return fmt.Errorf("candy %q: run step %q renders a document, which the host applies, not an install", candy, step.Run)
	}
	return nil
}
