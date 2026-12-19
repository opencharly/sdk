package deploykit

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/stepkit"
)

// emitContent renders a candy's own content into its image: each `file:` entry (D-IR-4), then
// each run: step in authored order, switching USER when the step's user differs. It returns the
// final USER, so the caller knows whether to reset it at the candy boundary.
func (g *Generator) emitContent(b *strings.Builder, layer CandyModel, img *buildkit.ResolvedBox, buildDir, contextRelPrefix string) (string, error) {
	user := "0" // every candy starts as root
	files := ResolveContent(layer, img).Files
	for _, dest := range slices.Sorted(maps.Keys(files)) {
		entry := files[dest]
		source, from := entry.Copy, "--from="+layer.GetName()+" "
		if entry.Content != nil {
			staged, err := StageInlineContent(buildDir, contextRelPrefix, layer.GetName(), *entry.Content)
			if err != nil {
				return user, err
			}
			source, from = staged, ""
		}
		if source != "" {
			fmt.Fprintf(b, "COPY %s--chmod=%04o %s %s\n", from, stepkit.ParseTaskMode(entry.Mode, 0o644), source, dest)
		}
		script, err := kit.RenderFileScript(dest, entry)
		if err != nil {
			return user, err
		}
		if script != "" {
			fmt.Fprintf(b, "RUN %s <<'OVFILE'\nset -e\n%sOVFILE\n", BuildStepShellHeredoc(), script)
		}
	}
	for _, step := range layer.RunOps() {
		if step.Render != nil {
			if g.Render == nil {
				return user, fmt.Errorf("candy %q: run step %q renders a document; this generator supplies no renderer (opencharly/sdk#868)", layer.GetName(), step.Run)
			}
			body, err := g.Render.RenderStep(context.Background(), &step)
			if err != nil {
				return user, fmt.Errorf("candy %q: run step %q: render: %w", layer.GetName(), step.Run, err)
			}
			fmt.Fprintf(b, "RUN %s <<'OVFILE'\nset -e\n%sOVFILE\n", BuildStepShellHeredoc(), stepkit.RenderWriteScript(step.Render.Out, body))
			continue
		}
		directive, _ := ResolveUserSpec(step.RunAs, img)
		if directive != user {
			fmt.Fprintf(b, "USER %s\n", directive)
			user = directive
		}
		emitRun(b, &step, layer.GetName(), img, user == "0" || user == "root")
	}
	return user, nil
}
