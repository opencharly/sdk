package deploykit

import (
	"maps"
	"slices"
)

// compile_content_steps.go — a candy's own content in the IR: one file step per `file:` entry
// (D-IR-4), then its `run:` steps in authored order.

// CompileFileSteps returns one FileStep per `file:` entry resolved for img (the candy-level base
// overlaid by the image's matching `os_override:` sections), by destination path, so a plan is
// the same for the same candy and a directory is placed before what lies under it.
func CompileFileSteps(layer CandyModel, img *ResolvedBox) []InstallStep {
	files := ResolveContent(layer, img).Files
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
	candyVars := ResolveContent(layer, img).Vars
	for i := range layer.Steps() {
		step := &layer.Steps()[i]
		if kw, err := step.StepKind(); err != nil || kw != KwRun {
			continue
		}
		userDir, _ := ResolveUserSpec(step.RunAs, img)
		out = append(out, &RunStep{
			Step:         step,
			CandyName:    layer.GetName(),
			CandyDir:     layer.GetSourceDir(),
			CtxPath:      layer.GetSourceDir(),
			ResolvedUser: userDir,
			CandyVars:    maps.Clone(candyVars),
			Distros:      img.Tags,
		})
	}
	return out, nil
}
