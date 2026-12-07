package buildcache

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestBuildArgsInjectsVersion pins the argument ORDER: go accepts build flags only before the
// package list, so the version flag must precede the target.
func TestBuildArgsInjectsVersion(t *testing.T) {
	got := buildArgs("./cmd/serve", "/tmp/out", "v0.2026341.727")
	want := []string{
		"build", "-buildvcs=false",
		"-ldflags", "-X github.com/opencharly/sdk.PluginVersion=v0.2026341.727",
		"-o", "/tmp/out", "./cmd/serve",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("buildArgs = %q, want %q", got, want)
	}

	plain := buildArgs("./cmd/serve", "/tmp/out", "")
	wantPlain := []string{"build", "-buildvcs=false", "-o", "/tmp/out", "./cmd/serve"}
	if !slices.Equal(plain, wantPlain) {
		t.Fatalf("buildArgs(no version) = %q, want %q", plain, wantPlain)
	}
}

// TestBuildWithVersionExecutes proves Build itself threads Request.Version into a REAL build:
// the built plugin prints the injected version, and a build without one prints nothing. It fails
// if Build drops req.Version, if buildArgs emits an invalid command, or if the flag order breaks.
func TestBuildWithVersionExecutes(t *testing.T) {
	srcDir, err := filepath.Abs(filepath.Join("testdata", "versionprobe"))
	if err != nil {
		t.Fatal(err)
	}

	built, err := Build(context.Background(), Request{SrcDir: srcDir, Name: "versionprobe", Version: "vTEST"})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	out, err := exec.Command(built.ViewPath).Output()
	if err != nil {
		t.Fatalf("run built plugin: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "vTEST" {
		t.Fatalf("built plugin reports %q, want the injected version vTEST", got)
	}

	plainSrc, err := filepath.Abs(filepath.Join("testdata", "versionprobe-plain"))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := Build(context.Background(), Request{SrcDir: plainSrc, Name: "versionprobe-plain"})
	if err != nil {
		t.Fatalf("Build(no version): %v", err)
	}
	out, err = exec.Command(plain.ViewPath).Output()
	if err != nil {
		t.Fatalf("run plain plugin: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "" {
		t.Fatalf("plain plugin reports %q, want no injected version", got)
	}
}
