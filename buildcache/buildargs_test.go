package buildcache

import (
	"slices"
	"testing"
)

// TestBuildArgsInjectsVersion proves the plugin build carries the derived version as an ldflag —
// and carries NO ldflag when the builder has none.
func TestBuildArgsInjectsVersion(t *testing.T) {
	got := buildArgs("./cmd/serve", "/tmp/out", "v0.2026341.727")
	want := []string{
		"build", "-buildvcs=false", "-o", "/tmp/out", "./cmd/serve",
		"-ldflags", "-X github.com/opencharly/sdk.PluginVersion=v0.2026341.727",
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
