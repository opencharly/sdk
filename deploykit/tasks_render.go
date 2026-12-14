package deploykit

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/kit"
)

// emitContent renders a candy's own content into its image: each `file:` entry (D-IR-4), then
// each run: step in authored order, switching USER when the step's user differs. It returns the
// final USER, so the caller knows whether to reset it at the candy boundary.
func (g *Generator) emitContent(b *strings.Builder, layer CandyModel, img *buildkit.ResolvedBox, buildDir, contextRelPrefix string) (string, error) {
	user := "0" // every candy starts as root
	files := layer.File()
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
			fmt.Fprintf(b, "COPY %s--chmod=%04o %s %s\n", from, kit.ParseTaskMode(entry.Mode, 0o644), source, dest)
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
		if step.Command == "" {
			return user, fmt.Errorf("run step %q renders a document, which a box build does not apply yet", step.Run)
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
