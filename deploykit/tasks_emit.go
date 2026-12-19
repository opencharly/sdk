package deploykit

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/spec"
)

// TaskVarRefPattern matches ${NAME} references in task fields.
var TaskVarRefPattern = regexp.MustCompile(`\$\{([A-Z_][A-Z0-9_]*)\}`)

// TaskUnresolvedRefs returns the names of ${VAR} references in s not in known.
func TaskUnresolvedRefs(s string, known map[string]bool) []string {
	matches := TaskVarRefPattern.FindAllStringSubmatch(s, -1)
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

// TaskSubstAutoExports substitutes the image-level auto-exports (USER/UID/GID/HOME)
// in s. ARCH/BUILD_ARCH are NOT substituted here.
func TaskSubstAutoExports(s string, img *buildkit.ResolvedBox) string {
	if s == "" || img == nil {
		return s
	}
	repl := map[string]string{
		"USER": img.User,
		"UID":  strconv.Itoa(img.UID),
		"GID":  strconv.Itoa(img.GID),
		"HOME": img.Home,
	}
	return TaskVarRefPattern.ReplaceAllStringFunc(s, func(match string) string {
		name := match[2 : len(match)-1]
		if v, ok := repl[name]; ok {
			return v
		}
		return match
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

// npmCacheDir is the npm build cache. Under /var/cache, not /tmp: a cache mount rooted under
// /tmp makes BuildKit materialise /tmp at the process umask instead of the lower layer's 1777.
const npmCacheDir = "/var/cache/charly/npm-cache"

// BuildStepShellHeredoc is the shell every emitted build step runs under: a POSIX sh stub that
// prefers /bin/bash, reading the script from stdin. A hardcoded bash would make every shell
// step unbuildable on a base that ships none.
func BuildStepShellHeredoc() string {
	return `sh -c 'SH=/bin/sh; [ -x /bin/bash ] && SH=/bin/bash; exec "$SH"' sh`
}

// emitRun emits one RUN for a run step: its command under its guard (stepkit.RenderRunCommand, the
// renderer the venue walk uses), with the candy's scratch stage at /ctx and the cache mounts of
// its user.
func emitRun(b *strings.Builder, step *spec.Step, layerStage string, img *buildkit.ResolvedBox, userIsRoot bool) {
	mounts := []string{fmt.Sprintf("--mount=type=bind,from=%s,source=/,target=/ctx", layerStage)}
	if userIsRoot && img.DistroDef != nil {
		if formatDef, ok := img.DistroDef.Format[img.Pkg]; ok {
			if cm := spec.RenderCacheMounts(formatDef.CacheMount, -1, 0, " ", false); cm != "" {
				mounts = append(mounts, cm)
			}
		}
	} else {
		mounts = append(mounts, buildkit.OwnedCacheMount(npmCacheDir, img.UID, img.GID).String())
	}
	fmt.Fprintf(b, "RUN %s %s <<'OVCMD'\nset -e\n%s\nOVCMD\n", strings.Join(mounts, " "), BuildStepShellHeredoc(),
		strings.TrimRight(stepkit.RenderRunCommand(step, "", nil), "\n"))
}

// Build-mode Containerfile emit helpers, relocated verbatim from charly/tasks.go
// (P8). vmshared.Step = spec.Step; ResolvedBox = buildkit.ResolvedBox. Behaviour is
// charly keeps thin var-alias shims (var buildArchExports = deploykit.BuildArchExports, …) so the
// other build/check/deploy callers stay unchanged until they relocate.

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
