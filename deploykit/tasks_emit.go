package deploykit

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/spec"
)

// TaskUnresolvedRefs returns the names of ${VAR} references in s not in known.
func TaskUnresolvedRefs(s string, known map[string]bool) []string {
	matches := stepkit.NameRefPattern.FindAllStringSubmatch(s, -1)
	var out []string
	seen := make(map[string]bool)
	for _, m := range matches {
		name := m[1]
		if !known[name] && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// ResolveUserSpec converts a task's `user:` field to (userDirective, chownPair).
func ResolveUserSpec(userField string, img *buildkit.ResolvedBox) (directive, chown string) {
	u := strings.TrimSpace(userField)
	if u == "${USER}" {
		return strconv.Itoa(img.UID), fmt.Sprintf("%d:%d", img.UID, img.GID)
	}
	u = TaskSubstAutoExports(u, img)
	if u == "" || u == "root" || u == "0" {
		return "0", ""
	}
	if strings.Contains(u, ":") {
		return u, u
	}
	if _, err := strconv.Atoi(u); err == nil {
		return u, u + ":" + u
	}
	return u, u + ":" + u
}

// stepAccount is the account a candy's run: step names (D-IR-8): run_as, else its scope, else root.
func stepAccount(step *spec.Step) string {
	if step.RunAs == "" && step.Scope == "user" {
		return "${USER}"
	}
	return step.RunAs
}

// TaskSubstAutoExports substitutes the image-level auto-exports (USER/UID/GID/HOME)
// in s. ARCH/BUILD_ARCH are NOT substituted here.
func TaskSubstAutoExports(s string, img *buildkit.ResolvedBox) string {
	if s == "" || img == nil {
		return s
	}
	return stepkit.SubstNames(s, map[string]string{
		"USER": img.User,
		"UID":  strconv.Itoa(img.UID),
		"GID":  strconv.Itoa(img.GID),
		"HOME": img.Home,
	})
}

// EmitVarsEnv writes ENV directives for candy.Vars and the build-arg-sourced ARCH
// auto-export. Sorts vars by key for deterministic output; emitted once per candy.
func EmitVarsEnv(b *strings.Builder, vars map[string]string) {
	b.WriteString("ARG TARGETARCH\n")
	b.WriteString("ENV ARCH=${TARGETARCH}\n")

	if len(vars) == 0 {
		return
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := vars[k]
		escaped := strings.ReplaceAll(v, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		fmt.Fprintf(b, "ENV %s=\"%s\"\n", k, escaped)
	}
}

// BuildStepShellHeredoc is the shell every emitted build step runs under: a POSIX sh stub that
// prefers /bin/bash, reading the script from stdin. A hardcoded bash would make every shell
// step unbuildable on a base that ships none.
func BuildStepShellHeredoc() string {
	return `sh -c 'SH=/bin/sh; [ -x /bin/bash ] && SH=/bin/bash; exec "$SH"' sh`
}

// Build-mode Containerfile emit helpers. ResolvedBox = buildkit.ResolvedBox.

// BuildArchExports emits the shell prelude that maps `uname -m` to a Go-style
// ARCH (amd64/arm64/arm) for download/build steps.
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
