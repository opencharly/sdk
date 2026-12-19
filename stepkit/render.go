package stepkit

// render.go — the pure step→shell render helpers, moved here (Part 2) so the ONE copy
// serves BOTH charly's in-proc deploy targets (package main re-exports via kit_aliases.go)
// AND an OUT-OF-PROCESS deploy/step plugin's WalkPlans. They operate on spec.Step + plain
// values only (no executor, no os.*, no provider registry). PRODUCING a rendered document is
// the host's leg, behind kit.RenderSeam (the CUE-aware renderer is opencharly/sdk#868); the
// functions here render a step's shell and write the bytes the seam produced, so they stay
// fully self-contained and importable by a leaf module.

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/opencharly/spec/spec"
)

// ShQuoteArg single-quotes an argument for POSIX shell embedding.
func ShQuoteArg(v string) string {
	if v == "" {
		return `''`
	}
	if !strings.ContainsAny(v, " \t\n\"'$*?[](){}<>|&;`\\!") {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// ShDoubleQuote wraps a string in double quotes for a shell context where variable
// expansion MUST still happen (e.g. download URLs that template ${BUILD_ARCH}). Escapes
// the metachars that break out of a double-quoted string, but deliberately does NOT escape
// `$` so authored ${FOO} / $FOO still expand.
func ShDoubleQuote(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, "`", "\\`")
	v = strings.ReplaceAll(v, `"`, `\"`)
	return `"` + v + `"`
}

// ShQuoteEnv single-quotes a value for POSIX sh (env.d export values). Inside single
// quotes nothing needs escaping except the single quote itself.
func ShQuoteEnv(v string) string {
	if v == "" {
		return `''`
	}
	if !strings.ContainsAny(v, " \t\n\"'$*?[](){}<>|&;`\\!") {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// ShDoubleQuotePath escapes a PATH-list value for use INSIDE double quotes, leaving `$`
// unescaped so `$PATH` expands at sourcing time.
func ShDoubleQuotePath(v string) string {
	r := strings.NewReplacer(`\`, `\\`, "`", "\\`", `"`, `\"`)
	return r.Replace(v)
}

// BuildArchExports emits the BUILD_ARCH=$(uname -m) + ARCH=<buildkit-triplet> shell
// preamble so a command or download URL can template ${ARCH}/${BUILD_ARCH} at deploy-time the
// same way the container build gets them from BuildKit's TARGETARCH.
func BuildArchExports() string {
	return "BUILD_ARCH=$(uname -m)\n" +
		"case \"$BUILD_ARCH\" in\n" +
		"  x86_64) ARCH=amd64 ;;\n" +
		"  aarch64) ARCH=arm64 ;;\n" +
		"  armv7l|armv7|armhf) ARCH=arm ;;\n" +
		"  *) ARCH=$BUILD_ARCH ;;\n" +
		"esac\n" +
		"export BUILD_ARCH ARCH\n"
}

// ParseTaskMode parses a candy task mode string ("0644","0o755") into a uint32 file mode,
// falling back to def when empty/unparseable.
func ParseTaskMode(mode string, def uint32) uint32 {
	if mode == "" {
		return def
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(mode, "0o"), 8, 32)
	if err != nil {
		return def
	}
	return uint32(v)
}

// TaskShellPreamble returns the BUILD_ARCH/ARCH exports plus the candy vars (sorted for
// deterministic output), so a command can reference ${ARCH} / ${MY_CANDY_VAR} at deploy time
// as it does at build time.
func TaskShellPreamble(candyVars map[string]string) string {
	var b strings.Builder
	b.WriteString(BuildArchExports())
	writeSortedExports(&b, candyVars)
	return b.String()
}

func writeSortedExports(b *strings.Builder, m map[string]string) {
	if len(m) == 0 {
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "export %s=%s\n", k, ShQuoteArg(m[k]))
	}
}

// RenderRunCommand renders a run step's command as the script its venue runs: the
// BUILD_ARCH/ARCH and candy `var:` exports, /ctx/ rewritten to the staged candy directory,
// and the step's guard (D-IR-2): creates: skips when the path exists, unless: when the
// command succeeds.
func RenderRunCommand(step *spec.Step, ctxPath string, candyVars map[string]string) string {
	body := step.Command
	if ctxPath != "" {
		body = strings.ReplaceAll(body, "/ctx/", ctxPath+"/")
	}
	body = TaskShellPreamble(candyVars) + body
	switch {
	case step.Guard == nil:
		return body
	case step.Guard.Creates != "":
		return WrapUnlessExistsBlock(body, step.Guard.Creates, "run")
	}
	return fmt.Sprintf("if ( %s ) >/dev/null 2>&1; then echo \"skipping run: its unless: command succeeded\"; else\n%s\nfi",
		step.Guard.Unless, strings.TrimRight(body, "\n"))
}

// RenderWriteScript is the shell that writes a rendered document to its out: path, for a venue
// with no file API (the live walk's executor). The heredoc's delimiter never occurs in the
// body, so no line of the document is mistaken for its end and no `$`/backtick is expanded.
func RenderWriteScript(out spec.AbsPath, body []byte) string {
	delim := "CHARLY_RENDER_EOF"
	for strings.Contains(string(body), delim) {
		delim += "_X"
	}
	return fmt.Sprintf("mkdir -p \"$(dirname %s)\"\ncat > %s <<'%s'\n%s\n%s\n", ShQuoteArg(filepath.Dir(string(out))), ShQuoteArg(string(out)), delim, strings.TrimRight(string(body), "\n"), delim)
}
