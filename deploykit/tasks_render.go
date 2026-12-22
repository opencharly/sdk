package deploykit

import (
	"context"
	"fmt"

	"path"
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
	become := func(account string) (chown string) {
		directive, chown := ResolveUserSpec(account, img)
		if directive != user {
			fmt.Fprintf(b, "USER %s\n", directive)
			user = directive
		}
		return chown
	}
	content := ResolveContent(layer, img)
	sub := pathNames(content, img, false)
	for _, f := range resolveFiles(content, sub) {
		dest, entry := f.dest, f.entry
		account := "root"
		if entry.Scope == "user" {
			account = "${USER}"
		}
		chown := become(account)
		source, from := entry.Copy, "--from="+layer.GetName()+" "
		if entry.Content != nil {
			staged, err := StageInlineContent(buildDir, contextRelPrefix, layer.GetName(), *entry.Content)
			if err != nil {
				return user, err
			}
			source, from = staged, ""
		}
		if source != "" {
			// COPY knows ${ARCH} from the build and no other name of the processor.
			placed := dest
			if strings.Contains(dest, "${BUILD_ARCH}") {
				placed = "/tmp/charly-file"
			}
			if chown != "" {
				// COPY runs as root: the user creates the directories, and may only write where a live install lets them.
				parent := stepkit.ShQuotePath(path.Dir(dest))
				fmt.Fprintf(b, "RUN %s <<'OVFILE'\nset -e\n%s%s[ -w %s ]\nOVFILE\n", BuildStepShellHeredoc(), stepkit.BuildArchExports(), stepkit.ShMakeParent(dest), parent)
				from += "--chown=" + chown + " "
			}
			fmt.Fprintf(b, "COPY %s--chmod=%04o %s %s\n", from, stepkit.ParseTaskMode(entry.Mode, 0o644), source, placed)
			if placed != dest {
				fmt.Fprintf(b, "RUN %s <<'OVFILE'\nset -e\n%s%smv -f %s %s\nOVFILE\n", BuildStepShellHeredoc(), stepkit.BuildArchExports(), stepkit.ShMakeParent(dest), placed, stepkit.ShQuotePath(dest))
			}
		}
		script, err := kit.RenderFileScript(dest, entry)
		if err != nil {
			return user, err
		}
		if script != "" {
			fmt.Fprintf(b, "RUN %s <<'OVFILE'\nset -e\n%sOVFILE\n", BuildStepShellHeredoc(), script)
		}
	}
	for _, authored := range layer.RunOps() {
		step := stepkit.SubstStepPaths(authored, sub)
		become(stepAccount(&step))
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
		emitRun(b, &step, layer.GetName(), img, user == "0" || user == "root")
	}
	return user, nil
}
