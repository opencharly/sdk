package deploykit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// intermediates_move_test.go — the candy fixtures over spec.CandyModel/spec.CandyView
// (NewSpecCandyModel, the production hydration constructor, doubles as the test fake).

// candyFixture builds a CandyModel test fixture from the two resolved-project
// envelope views (the specCandyAdapter test-fake precedent, candy_stage_test.go).
func candyFixture(m spec.CandyModel, v spec.CandyView) CandyModel {
	return NewSpecCandyModel(m, v)
}

// pixiCandy builds a CandyModel fixture that owns a REAL pixi.toml at a fresh
// t.TempDir(), so the specCandyAdapter's live fs-probe PixiManifest() reports
// it — mirroring the production *Candy.PixiManifest() semantics the old
// map[string]*Candy{..., HasPixiToml: true} fixtures exercised.
func pixiCandy(t *testing.T, m spec.CandyModel, v spec.CandyView) CandyModel {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pixi.toml"), []byte(""), 0o644); err != nil {
		t.Fatalf("write pixi.toml: %v", err)
	}
	m.SourceDir = dir
	return NewSpecCandyModel(m, v)
}

// miseCandy writes a mise.toml (or .tool-versions) into a temp dir so the
// specCandyAdapter's live fs-probe HasFile() reports it — the same pattern as
// pixiCandy, proving BoxNeedsBuilder recognizes the mise detection files.
func miseCandy(t *testing.T, m spec.CandyModel, v spec.CandyView, file string) CandyModel {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(""), 0o644); err != nil {
		t.Fatalf("write %s: %v", file, err)
	}
	m.SourceDir = dir
	return NewSpecCandyModel(m, v)
}

// TestImageNeedsBuilder_MiseDetection proves the mise detection-builder trigger:
// a candy shipping mise.toml OR .tool-versions makes BoxNeedsBuilder return true
// (the build-graph ordering fix — the builder box must enter the build order).
func TestImageNeedsBuilder_MiseDetection(t *testing.T) {
	layers := map[string]CandyModel{
		"mise-toml": miseCandy(t, spec.CandyModel{Name: "mise-toml"}, spec.CandyView{}, "mise.toml"),
		"tool-vers": miseCandy(t, spec.CandyModel{Name: "tool-vers"}, spec.CandyView{}, ".tool-versions"),
		"plain":     candyFixture(spec.CandyModel{Name: "plain"}, spec.CandyView{}),
	}
	images := map[string]*buildkit.ResolvedBox{
		"mise-toml": {ResolvedBox: spec.ResolvedBox{Name: "mise-toml", Base: "ext:1", IsExternalBase: true, Candy: []string{"mise-toml"}}},
		"tool-vers": {ResolvedBox: spec.ResolvedBox{Name: "tool-vers", Base: "ext:1", IsExternalBase: true, Candy: []string{"tool-vers"}}},
		"plain":     {ResolvedBox: spec.ResolvedBox{Name: "plain", Base: "ext:1", IsExternalBase: true, Candy: []string{"plain"}}},
	}
	if !BoxNeedsBuilder(images["mise-toml"], images, layers) {
		t.Error("mise-toml candy should need builder (ships mise.toml)")
	}
	if !BoxNeedsBuilder(images["tool-vers"], images, layers) {
		t.Error("tool-vers candy should need builder (ships .tool-versions)")
	}
	if BoxNeedsBuilder(images["plain"], images, layers) {
		t.Error("plain candy should not need builder (no detection file)")
	}
}

// TestImageNeedsBuilder needs a REAL pixi.toml on "python" — BoxNeedsBuilder
// reads layer.PixiManifest() directly (graph.go), so "pixi" (root.yml only)
// vs "python" (pixi.toml-owning) must be genuinely distinguishable via the fs
// probe, not just a field flag.
func TestImageNeedsBuilder(t *testing.T) {
	layers := map[string]CandyModel{
		"pixi":    candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python":  pixiCandy(t, spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"nodejs":  candyFixture(spec.CandyModel{Name: "nodejs"}, spec.CandyView{}),
		"tooling": candyFixture(spec.CandyModel{Name: "tooling"}, spec.CandyView{}),
	}

	images := map[string]*buildkit.ResolvedBox{"builder": {ResolvedBox: spec.ResolvedBox{Name: "builder", Base: "ext:1", IsExternalBase: true, Candy: []string{"pixi", "nodejs", "tooling"}}}, "base": {ResolvedBox: spec.ResolvedBox{Name: "base", Base: "ext:1", IsExternalBase: true, Candy: []string{"pixi"}}}, "app": {ResolvedBox: spec.ResolvedBox{Name: "app", Base: "base", IsExternalBase: false, Candy: []string{"python"}}}, "simple": {ResolvedBox: spec.ResolvedBox{Name: "simple", Base: "ext:1", IsExternalBase: true, Candy: []string{"tooling"}}}}

	// pixi has root.yml only (no pixi.toml) → does NOT need builder
	if BoxNeedsBuilder(images["base"], images, layers) {
		t.Error("base should not need builder (pixi has root.yml only, no pixi.toml)")
	}

	// app has python which has pixi.toml → NEEDS builder
	if !BoxNeedsBuilder(images["app"], images, layers) {
		t.Error("app should need builder (python has pixi.toml)")
	}

	// simple has tooling (root.yml only) → does NOT need builder
	if BoxNeedsBuilder(images["simple"], images, layers) {
		t.Error("simple should not need builder (tooling has root.yml only)")
	}

	// nil candies → conservative true
	if !BoxNeedsBuilder(images["simple"], images, nil) {
		t.Error("nil candies should return true (conservative)")
	}
}

// --- migrated from charly/intermediates_determinism_test.go ---
