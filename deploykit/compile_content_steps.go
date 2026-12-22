package deploykit

import (
	"maps"
	"slices"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/spec"
)

// compile_content_steps.go — a candy's own content in the IR: one file step per `file:` entry
// (D-IR-4), then its `run:` steps in authored order.

// CompileFileSteps returns one FileStep per `file:` entry resolved for img (the candy-level base
// overlaid by the image's matching `os_override:` sections), by destination path, so a plan is
// the same for the same candy and a directory is placed before what lies under it.
func CompileFileSteps(layer CandyModel, img *ResolvedBox, hostCtx HostContext) []InstallStep {
	content := ResolveContent(layer, img)
	files := resolveFiles(content, pathNames(content, img, hostCtx.MachineVenue))
	out := make([]InstallStep, 0, len(files))
	for _, f := range files {
		out = append(out, &FileStep{Dest: f.dest, File: f.entry, CandyName: layer.GetName(), CandyDir: layer.GetSourceDir()})
	}
	return out
}

// pathNames returns the substitution of a candy's paths (D-SCH-7): its own var:, then the names of
// the box's user. A machine is asked for its own user when the plan runs, so there they stay.
func pathNames(content ResolvedContent, img *ResolvedBox, machine bool) func(string) string {
	return func(s string) string {
		s = stepkit.SubstNames(s, content.Vars)
		if machine {
			return s
		}
		return TaskSubstAutoExports(s, img)
	}
}

type resolvedFile struct {
	dest  string
	entry spec.File
}

// resolveFiles returns the candy's files with sub applied to their paths, by destination.
func resolveFiles(content ResolvedContent, sub func(string) string) []resolvedFile {
	files := make([]resolvedFile, 0, len(content.Files))
	for _, key := range slices.Sorted(maps.Keys(content.Files)) {
		dest, entry := kit.SubstFile(key, content.Files[key], sub)
		files = append(files, resolvedFile{dest, entry})
	}
	slices.SortStableFunc(files, func(a, b resolvedFile) int { return strings.Compare(a.dest, b.dest) })
	return files
}

// CompileRunSteps returns one RunStep per `run:` step, carrying the candy's `var:` for a
// venue whose shell has no other source of it.
func CompileRunSteps(layer CandyModel, img *ResolvedBox, hostCtx HostContext) ([]InstallStep, error) {
	var out []InstallStep
	content := ResolveContent(layer, img)
	sub := pathNames(content, img, hostCtx.MachineVenue)
	for i := range layer.Steps() {
		step := &layer.Steps()[i]
		if kw, err := step.StepKind(); err != nil || kw != KwRun {
			continue
		}
		userDir, _ := ResolveUserSpec(stepAccount(step), img)
		run := stepkit.SubstStepPaths(*step, sub)
		out = append(out, &RunStep{
			Step:         &run,
			CandyName:    layer.GetName(),
			CandyDir:     layer.GetSourceDir(),
			CtxPath:      layer.GetSourceDir(),
			ResolvedUser: userDir,
			CandyVars:    maps.Clone(content.Vars),
			Distros:      img.Tags,
		})
	}
	return out, nil
}
