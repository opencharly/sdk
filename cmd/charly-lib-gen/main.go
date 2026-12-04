// Command charly-lib-gen generates the source of the shared charly-lib host
// binary from a DATA pins list — the generic, plugin-agnostic aggregation step.
//
// charly-lib is ONE static binary that hosts many out-of-process plugins and
// dispatches them by argv[0] (see github.com/opencharly/sdk/charlylib). The host
// must import each plugin's cmd/serve package, but hardcoding those imports
// would couple the shared host to specific plugins. So this generator takes a
// pins list (the SAME `<name>@<tag>` format charly's
// scripts/host-command-plugins.txt already uses) and emits:
//
//   - go.mod  — requiring the sdk + each pinned plugin module at its Go tag
//   - main.go — a charlylib.Registry literal registering each plugin
//
// Adding a plugin therefore changes only the data (the pins list), never the
// shared library and never charly core. Deterministic: the same pins + sdk
// version produce byte-identical output (guarded by the reproducibility test).
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/opencharly/sdk/charlylib/hostgen"
)

func main() {
	var (
		pinsPath   = flag.String("pins", "", "path to the <name>@<tag> pins list (required)")
		outDir     = flag.String("out", "", "output directory for the generated module (required)")
		modulePath = flag.String("module", "github.com/opencharly/charly-lib", "module path of the generated host binary")
		sdkVersion = flag.String("sdk-version", "", "github.com/opencharly/sdk Go module version to require (required)")
		goVersion  = flag.String("go", hostgen.DefaultGoVersion, "go directive for the generated go.mod")
		check      = flag.Bool("check", false, "do not write; verify <out> already matches what would be generated (reproducibility gate)")
	)
	flag.Parse()

	for name, v := range map[string]string{"pins": *pinsPath, "out": *outDir, "sdk-version": *sdkVersion} {
		if strings.TrimSpace(v) == "" {
			fmt.Fprintf(os.Stderr, "charly-lib-gen: -%s is required\n", name)
			os.Exit(2)
		}
	}

	files, _, err := hostgen.Generate(*pinsPath, *modulePath, *sdkVersion, *goVersion)
	if err != nil {
		fmt.Fprintf(os.Stderr, "charly-lib-gen: %v\n", err)
		os.Exit(1)
	}

	if *check {
		if err := hostgen.CheckGenerated(*outDir, files); err != nil {
			fmt.Fprintf(os.Stderr, "charly-lib-gen: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "charly-lib-gen: mkdir %s: %v\n", *outDir, err)
		os.Exit(1)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(*outDir, name), data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "charly-lib-gen: write %s: %v\n", name, err)
			os.Exit(1)
		}
	}
}
