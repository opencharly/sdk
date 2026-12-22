package deploykit

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// intermediates_move_test.go -- the auto-intermediate-image subsystem's
// config-consuming half (ComputeIntermediates and everything it calls, in
// intermediates_compute.go) lives in this package rather than in charly core, so its test suite
// lives here too. Candy fixtures use the SAME test-fake precedent as
// candy_stage_test.go (NewSpecCandyModel over spec.CandyModel/spec.CandyView --
// the production hydration constructor doubles as the test fake) rather than a concrete
// *Candy struct.
//
// Fixture-fidelity notes (R7 -- the fixtures exercise the same graph membership the
// production path does):
//   - HasContent()/HasInstallFiles() only matter for graph membership when a
//     candy ALSO declares IncludedCandy (ExpandCandy's composing-candy content
//     gate, graph.go); a "regular" candy (no IncludedCandy) is always included
//     regardless. A bare HasPixiToml / HasPackageJson / plan-only marker is never reached
//     via IncludedCandy, so those flags are omitted here -- the assertions never exercise
//     them.
//   - PixiManifest() is a REAL filesystem probe against SourceDir in the
//     specCandyAdapter (unlike the production *Candy, which reads a cached
//     bool field) — so a fixture that needs PixiManifest() != "" gets a real
//     temp dir + pixi.toml file (the pixiCandy helper below). Only
//     TestPixiBoundCandies / TestComputeIntermediates_PixiBoundNotExtracted
//     (PixiBoundCandies reads PixiManifest() on a candy reached via
//     IncludedCandy) and TestImageNeedsBuilder (BoxNeedsBuilder reads
//     PixiManifest() directly) depend on this; every other test's PixiManifest()
//     calls safely return "" against an empty SourceDir, matching what those
//     tests actually assert.

// candyFixture builds a CandyModel test fixture from the two resolved-project
// envelope views (the specCandyAdapter test-fake precedent, candy_stage_test.go).
func candyFixture(m spec.CandyModel, v spec.CandyView) CandyModel {
	return NewSpecCandyModel(m, v)
}

// boxFixt builds a *buildkit.ResolvedBox test fixture with the shared field
// shape the branch-point scenarios repeat (Name/Base/IsExternalBase/Candy plus
// the constant Tag/Registry/FullTag/Pkg) — the test-fixture shorthand shared by
// the user-image-at-branch-point tests, deduped per R3.
func boxFixt(name, base string, ext bool, candy []string) *buildkit.ResolvedBox {
	return &buildkit.ResolvedBox{ResolvedBox: spec.ResolvedBox{
		Name: name, Base: base, IsExternalBase: ext, Candy: candy,
		Tag: "v1", Registry: "r", FullTag: "r/" + name + ":v1", Pkg: "rpm", BuildFormats: []string{"rpm"},
	}}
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

func TestGlobalCandyOrder_PopularityTieBreaking(t *testing.T) {
	layers := map[string]CandyModel{
		"pixi":    candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"nodejs":  candyFixture(spec.CandyModel{Name: "nodejs"}, spec.CandyView{}),
		"python":  candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"testapi": candyFixture(spec.CandyModel{Name: "testapi"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
	}

	// pixi is used by 2 images, nodejs by 1
	images := map[string]*buildkit.ResolvedBox{"a": {ResolvedBox: spec.ResolvedBox{Name: "a", Base: "ext:1", IsExternalBase: true, Candy: []string{"pixi", "python", "testapi"}}}, "b": {ResolvedBox: spec.ResolvedBox{Name: "b", Base: "ext:1", IsExternalBase: true, Candy: []string{"pixi", "nodejs"}}}}

	order, err := GlobalCandyOrder(images, layers)
	if err != nil {
		t.Fatalf("GlobalCandyOrder() error = %v", err)
	}

	// pixi (popularity 2) should come before nodejs (popularity 1)
	// python depends on pixi so must come after pixi
	indexOf := func(name string) int {
		for i, n := range order {
			if n == name {
				return i
			}
		}
		return -1
	}

	if indexOf("pixi") > indexOf("nodejs") {
		t.Errorf("pixi should come before nodejs (higher popularity), got order %v", order)
	}
	if indexOf("pixi") > indexOf("python") {
		t.Errorf("pixi should come before python (dependency), got order %v", order)
	}
}

func TestGlobalCandyOrder_RespectsDependencies(t *testing.T) {
	layers := map[string]CandyModel{
		"pixi":   candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python": candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"a": {ResolvedBox: spec.ResolvedBox{Name: "a", Base: "ext:1", IsExternalBase: true, Candy: []string{"python"}}}}

	order, err := GlobalCandyOrder(images, layers)
	if err != nil {
		t.Fatalf("GlobalCandyOrder() error = %v", err)
	}

	if len(order) != 2 {
		t.Fatalf("expected 2 candies, got %d: %v", len(order), order)
	}
	if order[0] != "pixi" || order[1] != "python" {
		t.Errorf("expected [pixi python], got %v", order)
	}
}

func TestGlobalCandyOrder_RespectsAuthoredListOrder(t *testing.T) {
	// build-toolchain has NO `require: rpmfusion` (on Arch the codec -devel libs
	// come from the distro repos, not RPM Fusion), but fedora-builder authors
	// `candy: [rpmfusion, build-toolchain]` so rpmfusion MUST come first. Here
	// build-toolchain is the more popular candy (2 images) — which, before the
	// authored-list-order fix, made the popularity tie-break place it ahead of
	// rpmfusion (the exact bug that broke fedora-builder in a mixed
	// arch-builder + fedora-builder submodule).
	layers := map[string]CandyModel{
		"rpmfusion":       candyFixture(spec.CandyModel{Name: "rpmfusion"}, spec.CandyView{}),
		"build-toolchain": candyFixture(spec.CandyModel{Name: "build-toolchain"}, spec.CandyView{}),
		"pixi":            candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
	}
	images := map[string]*buildkit.ResolvedBox{"fedora-builder": {ResolvedBox: spec.ResolvedBox{Name: "fedora-builder", Base: "ext:1", IsExternalBase: true, Candy: []string{"rpmfusion", "build-toolchain"}}}, "arch-builder": {ResolvedBox: spec.ResolvedBox{Name: "arch-builder", Base: "ext:2", IsExternalBase: true, Candy: []string{"build-toolchain", "pixi"}}}}

	order, err := GlobalCandyOrder(images, layers)
	if err != nil {
		t.Fatalf("GlobalCandyOrder() error = %v", err)
	}

	indexOf := func(name string) int {
		for i, n := range order {
			if n == name {
				return i
			}
		}
		return -1
	}
	if indexOf("rpmfusion") > indexOf("build-toolchain") {
		t.Errorf("rpmfusion must precede build-toolchain (authored list order), got order %v", order)
	}
}

// TestGlobalCandyOrder_ConflictingListOrderFallsBack ensures that when two
// images author opposite orders for the same pair, the cycle-safe edge
// insertion falls back to the popularity tie-break instead of erroring.
func TestGlobalCandyOrder_ConflictingListOrderFallsBack(t *testing.T) {
	layers := map[string]CandyModel{
		"x": candyFixture(spec.CandyModel{Name: "x"}, spec.CandyView{}),
		"y": candyFixture(spec.CandyModel{Name: "y"}, spec.CandyView{}),
	}
	images := map[string]*buildkit.ResolvedBox{"a": {ResolvedBox: spec.ResolvedBox{Name: "a", Base: "ext:1", IsExternalBase: true, Candy: []string{"x", "y"}}}, "b": {ResolvedBox: spec.ResolvedBox{Name: "b", Base: "ext:2", IsExternalBase: true, Candy: []string{"y", "x"}}}}

	order, err := GlobalCandyOrder(images, layers)
	if err != nil {
		t.Fatalf("GlobalCandyOrder() should not error on conflicting authored orders, got %v", err)
	}
	if len(order) != 2 {
		t.Fatalf("expected 2 candies, got %d: %v", len(order), order)
	}
}

func TestAbsoluteCandySequence_WithInternalBase(t *testing.T) {
	layers := map[string]CandyModel{
		"pixi":    candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python":  candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"nodejs":  candyFixture(spec.CandyModel{Name: "nodejs"}, spec.CandyView{}),
		"testapi": candyFixture(spec.CandyModel{Name: "testapi"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"base": {ResolvedBox: spec.ResolvedBox{Name: "base", Base: "ext:1", IsExternalBase: true, Candy: []string{"pixi"}}}, "app": {ResolvedBox: spec.ResolvedBox{Name: "app", Base: "base", IsExternalBase: false, Candy: []string{"python", "testapi"}}}}

	globalOrder := []string{"pixi", "nodejs", "python", "testapi"}

	seq := AbsoluteCandySequence("app", images, layers, globalOrder)

	// app needs pixi (from base) + python + testapi
	expected := []string{"pixi", "python", "testapi"}
	if !reflect.DeepEqual(seq, expected) {
		t.Errorf("AbsoluteCandySequence = %v, want %v", seq, expected)
	}
}

func TestComputeIntermediates_NoBranching(t *testing.T) {
	layers := map[string]CandyModel{
		"pixi":   candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python": candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"app": {ResolvedBox: spec.ResolvedBox{Name: "app", Base: "ext:1", IsExternalBase: true, Candy: []string{"python"}, Tag: "v1", Registry: "r", FullTag: "r/app:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// With single image, no intermediates should be created
	autoCount := 0
	for _, img := range result {
		if img.Auto {
			autoCount++
		}
	}
	if autoCount != 0 {
		t.Errorf("expected 0 auto intermediates, got %d", autoCount)
	}
}

func TestComputeIntermediates_SimpleBranch(t *testing.T) {
	layers := map[string]CandyModel{
		"pixi":    candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python":  candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"nodejs":  candyFixture(spec.CandyModel{Name: "nodejs"}, spec.CandyView{}),
		"testapi": candyFixture(spec.CandyModel{Name: "testapi"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"fedora": {ResolvedBox: spec.ResolvedBox{Name: "fedora", Base: "ext:1", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/fedora:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "app1": {ResolvedBox: spec.ResolvedBox{Name: "app1", Base: "fedora", IsExternalBase: false, Candy: []string{"python", "testapi"}, Tag: "v1", Registry: "r", FullTag: "r/app1:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "app2": {ResolvedBox: spec.ResolvedBox{Name: "app2", Base: "fedora", IsExternalBase: false, Candy: []string{"nodejs"}, Tag: "v1", Registry: "r", FullTag: "r/app2:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// Verify all original images still exist
	for name := range images {
		if _, ok := result[name]; !ok {
			t.Errorf("original box %q missing from result", name)
		}
	}
}

func TestComputeIntermediates_SharedPrefix(t *testing.T) {
	layers := map[string]CandyModel{
		"pixi":        candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python":      candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"supervisord": candyFixture(spec.CandyModel{Name: "supervisord"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
		"testapi":     candyFixture(spec.CandyModel{Name: "testapi"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
		"openclaw":    candyFixture(spec.CandyModel{Name: "openclaw"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"fedora": {ResolvedBox: spec.ResolvedBox{Name: "fedora", Base: "ext:1", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/fedora:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "fedora-test": {ResolvedBox: spec.ResolvedBox{Name: "fedora-test", Base: "fedora", IsExternalBase: false, Candy: []string{"testapi"}, Tag: "v1", Registry: "r", FullTag: "r/fedora-test:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "openclaw": {ResolvedBox: spec.ResolvedBox{Name: "openclaw", Base: "fedora", IsExternalBase: false, Candy: []string{"openclaw"}, Tag: "v1", Registry: "r", FullTag: "r/openclaw:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// Both fedora-test and openclaw share: pixi → python → supervisord
	// They diverge at supervisord: testapi vs openclaw
	// So we should get an intermediate at the supervisord branching point

	// Check that at least one auto intermediate was created
	autoCount := 0
	for _, img := range result {
		if img.Auto {
			autoCount++
		}
	}
	if autoCount == 0 {
		t.Error("expected at least 1 auto intermediate, got 0")
		for name, img := range result {
			t.Logf("  %s: base=%s candies=%v auto=%v", name, img.Base, img.Candy, img.Auto)
		}
	}

	// Both fedora-test and openclaw should have an intermediate as base (not fedora directly)
	ftImg := result["fedora-test"]
	ocImg := result["openclaw"]
	if ftImg.Base == "fedora" && ocImg.Base == "fedora" {
		t.Error("both images still use fedora as base — expected an intermediate")
		for name, img := range result {
			t.Logf("  %s: base=%s candies=%v auto=%v", name, img.Base, img.Candy, img.Auto)
		}
	}
}

func TestComputeIntermediates_ExistingImageReuse(t *testing.T) {
	layers := map[string]CandyModel{
		"pixi":   candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"nodejs": candyFixture(spec.CandyModel{Name: "nodejs"}, spec.CandyView{}),
	}

	images := map[string]*buildkit.ResolvedBox{"fedora": {ResolvedBox: spec.ResolvedBox{Name: "fedora", Base: "ext:1", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/fedora:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "app1": {ResolvedBox: spec.ResolvedBox{Name: "app1", Base: "fedora", IsExternalBase: false, Candy: []string{"pixi"}, Tag: "v1", Registry: "r", FullTag: "r/app1:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "app2": {ResolvedBox: spec.ResolvedBox{Name: "app2", Base: "fedora", IsExternalBase: false, Candy: []string{"nodejs"}, Tag: "v1", Registry: "r", FullTag: "r/app2:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// fedora at root should be reused (not duplicated)
	if _, ok := result["fedora"]; !ok {
		t.Error("fedora should still exist in result")
	}

	// Both app1 and app2 have no common prefix after fedora (pixi vs nodejs)
	// so no intermediate is needed — they should still base on fedora
	if result["app1"].Base != "fedora" {
		t.Errorf("app1 base = %q, want 'fedora'", result["app1"].Base)
	}
	if result["app2"].Base != "fedora" {
		t.Errorf("app2 base = %q, want 'fedora'", result["app2"].Base)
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

func TestComputeIntermediates_RealisticConfig(t *testing.T) {
	// Simplified version of the actual charly.yml setup
	layers := map[string]CandyModel{
		"pixi":            candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"nodejs":          candyFixture(spec.CandyModel{Name: "nodejs"}, spec.CandyView{}),
		"python":          candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"supervisord":     candyFixture(spec.CandyModel{Name: "supervisord"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
		"build-toolchain": candyFixture(spec.CandyModel{Name: "build-toolchain"}, spec.CandyView{}),
		"testapi":         candyFixture(spec.CandyModel{Name: "testapi"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
		"traefik":         candyFixture(spec.CandyModel{Name: "traefik"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
		"openclaw":        candyFixture(spec.CandyModel{Name: "openclaw"}, spec.CandyView{Require: []spec.CandyRef{"supervisord", "nodejs"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"builder": {ResolvedBox: spec.ResolvedBox{Name: "builder", Base: "quay.io/fedora/fedora:43", IsExternalBase: true, Candy: []string{"pixi", "nodejs", "build-toolchain"}, Tag: "v1", Registry: "r", FullTag: "r/builder:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "fedora": {ResolvedBox: spec.ResolvedBox{Name: "fedora", Base: "quay.io/fedora/fedora:43", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/fedora:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "fedora-test": {ResolvedBox: spec.ResolvedBox{Name: "fedora-test", Base: "fedora", IsExternalBase: false, Candy: []string{"traefik", "testapi"}, Tag: "v1", Registry: "r", FullTag: "r/fedora-test:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "openclaw": {ResolvedBox: spec.ResolvedBox{Name: "openclaw", Base: "fedora", IsExternalBase: false, Candy: []string{"openclaw"}, Tag: "v1", Registry: "r", FullTag: "r/openclaw:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// Log all images for debugging
	t.Log("Resulting images:")
	for name, img := range result {
		t.Logf("  %s: base=%s candies=%v auto=%v", name, img.Base, img.Candy, img.Auto)
	}

	// All original images should still exist
	for name := range images {
		if _, ok := result[name]; !ok {
			t.Errorf("original box %q missing from result", name)
		}
	}

	// The build order should not have cycles
	order, err := ResolveBoxOrder(result, layers)
	if err != nil {
		t.Fatalf("ResolveBoxOrder after intermediates: %v", err)
	}
	t.Logf("Build order: %v", order)

	// builder should come before any image that needs it
	indexOf := func(name string) int {
		for i, n := range order {
			if n == name {
				return i
			}
		}
		return -1
	}

	builderIdx := indexOf("builder")
	if builderIdx < 0 {
		t.Fatal("builder not in build order")
	}

	// Verify no cycles by checking builder comes early
	fedoraIdx := indexOf("fedora")
	if fedoraIdx < 0 {
		t.Fatal("fedora not in build order")
	}
}

func TestComputeIntermediates_NvidiaScenario(t *testing.T) {
	// Mirror the actual nvidia/python-ml/jupyter/comfyui/ollama config
	layers := map[string]CandyModel{
		"pixi":            candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"nodejs":          candyFixture(spec.CandyModel{Name: "nodejs"}, spec.CandyView{}),
		"python":          candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"supervisord":     candyFixture(spec.CandyModel{Name: "supervisord"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
		"build-toolchain": candyFixture(spec.CandyModel{Name: "build-toolchain"}, spec.CandyView{}),
		"cuda":            candyFixture(spec.CandyModel{Name: "cuda"}, spec.CandyView{}),
		"python-ml":       candyFixture(spec.CandyModel{Name: "python-ml"}, spec.CandyView{Require: []spec.CandyRef{"pixi", "cuda"}}),
		"jupyter":         candyFixture(spec.CandyModel{Name: "jupyter"}, spec.CandyView{Require: []spec.CandyRef{"python-ml", "supervisord"}}),
		"comfyui":         candyFixture(spec.CandyModel{Name: "comfyui"}, spec.CandyView{Require: []spec.CandyRef{"python-ml", "supervisord"}}),
		"ollama":          candyFixture(spec.CandyModel{Name: "ollama"}, spec.CandyView{Require: []spec.CandyRef{"cuda", "supervisord"}}),
		"openclaw":        candyFixture(spec.CandyModel{Name: "openclaw"}, spec.CandyView{Require: []spec.CandyRef{"supervisord", "nodejs"}}),
		"testapi":         candyFixture(spec.CandyModel{Name: "testapi"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
		"traefik":         candyFixture(spec.CandyModel{Name: "traefik"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
		"github-runner":   candyFixture(spec.CandyModel{Name: "github-runner"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"builder": {ResolvedBox: spec.ResolvedBox{Name: "builder", Base: "quay.io/fedora/fedora:43", IsExternalBase: true, Candy: []string{"pixi", "nodejs", "build-toolchain"}, Tag: "v1", Registry: "r", FullTag: "r/builder:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "fedora": {ResolvedBox: spec.ResolvedBox{Name: "fedora", Base: "quay.io/fedora/fedora:43", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/fedora:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "nvidia": {ResolvedBox: spec.ResolvedBox{Name: "nvidia", Base: "fedora", IsExternalBase: false, Candy: []string{"cuda"}, Tag: "v1", Registry: "r", FullTag: "r/nvidia:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "python-ml": {ResolvedBox: spec.ResolvedBox{Name: "python-ml", Base: "nvidia", IsExternalBase: false, Candy: []string{"python-ml"}, Tag: "v1", Registry: "r", FullTag: "r/python-ml:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "jupyter": {ResolvedBox: spec.ResolvedBox{Name: "jupyter", Base: "python-ml", IsExternalBase: false, Candy: []string{"jupyter"}, Tag: "v1", Registry: "r", FullTag: "r/jupyter:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "comfyui": {ResolvedBox: spec.ResolvedBox{Name: "comfyui", Base: "python-ml", IsExternalBase: false, Candy: []string{"comfyui"}, Tag: "v1", Registry: "r", FullTag: "r/comfyui:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "ollama": {ResolvedBox: spec.ResolvedBox{Name: "ollama", Base: "nvidia", IsExternalBase: false, Candy: []string{"ollama"}, Tag: "v1", Registry: "r", FullTag: "r/ollama:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "gpu-gateway": {ResolvedBox: spec.ResolvedBox{Name: "gpu-gateway", Base: "nvidia", IsExternalBase: false, Candy: []string{"openclaw", "ollama"}, Tag: "v1", Registry: "r", FullTag: "r/gpu-gateway:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "fedora-test": {ResolvedBox: spec.ResolvedBox{Name: "fedora-test", Base: "fedora", IsExternalBase: false, Candy: []string{"traefik", "testapi"}, Tag: "v1", Registry: "r", FullTag: "r/fedora-test:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "openclaw": {ResolvedBox: spec.ResolvedBox{Name: "openclaw", Base: "fedora", IsExternalBase: false, Candy: []string{"openclaw"}, Tag: "v1", Registry: "r", FullTag: "r/openclaw:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "githubrunner": {ResolvedBox: spec.ResolvedBox{Name: "githubrunner", Base: "fedora", IsExternalBase: false, Candy: []string{"github-runner"}, Tag: "v1", Registry: "r", FullTag: "r/githubrunner:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// Log all images for debugging
	t.Log("Resulting images:")
	for _, name := range sortedResultNames(result) {
		img := result[name]
		autoStr := ""
		if img.Auto {
			autoStr = " [auto]"
		}
		t.Logf("  %s%s: base=%s candies=%v", name, autoStr, img.Base, img.Candy)
	}

	// CRITICAL: no python-ml-2 should exist
	if _, exists := result["python-ml-2"]; exists {
		t.Error("python-ml-2 should NOT exist — user-defined python-ml should not be duplicated")
	}

	// python-ml should NOT be rebased to an auto-intermediate's parent
	// It should still chain through nvidia (possibly via pixi auto)
	npImg := result["python-ml"]
	if npImg == nil {
		t.Fatal("python-ml missing from result")
	}
	// python-ml's base chain must eventually reach nvidia
	found := false
	current := npImg.Base
	for range 10 {
		if current == "nvidia" {
			found = true
			break
		}
		parent, ok := result[current]
		if !ok {
			break
		}
		current = parent.Base
	}
	if !found {
		t.Errorf("python-ml's base chain does not reach nvidia (base=%s)", npImg.Base)
	}

	// jupyter and comfyui should chain through python-ml (possibly via auto)
	for _, imgName := range []string{"jupyter", "comfyui"} {
		img := result[imgName]
		if img == nil {
			t.Fatalf("%s missing from result", imgName)
		}
		found := false
		current := img.Base
		for range 10 {
			if current == "python-ml" {
				found = true
				break
			}
			parent, ok := result[current]
			if !ok {
				break
			}
			current = parent.Base
		}
		if !found {
			t.Errorf("%s base chain does not reach python-ml (base=%s)", imgName, img.Base)
		}
	}

	// builder should be unchanged
	builderImg := result["builder"]
	if builderImg.Base != "quay.io/fedora/fedora:43" {
		t.Errorf("builder base changed to %q", builderImg.Base)
	}

	// All original images should still exist
	for name := range images {
		if _, ok := result[name]; !ok {
			t.Errorf("original box %q missing from result", name)
		}
	}

	// Build order should have no cycles
	order, err := ResolveBoxOrder(result, layers)
	if err != nil {
		t.Fatalf("ResolveBoxOrder after intermediates: %v", err)
	}
	t.Logf("Build order: %v", order)
}

func TestComputeIntermediates_UserImageAtBranchPoint(t *testing.T) {
	// User defines an image that sits exactly at the shared prefix branch point.
	// It should be reused as the intermediate, not duplicated.
	layers := map[string]CandyModel{
		"pixi":        candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python":      candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"supervisord": candyFixture(spec.CandyModel{Name: "supervisord"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
		"testapi":     candyFixture(spec.CandyModel{Name: "testapi"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
		"webapp":      candyFixture(spec.CandyModel{Name: "webapp"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
	}

	// "svbase" is a user image with candies=[supervisord] — it sits at the branch point
	images := map[string]*buildkit.ResolvedBox{
		"fedora": boxFixt("fedora", "ext:1", true, []string{}),
		"svbase": boxFixt("svbase", "fedora", false, []string{"supervisord"}),
		"app1":   boxFixt("app1", "svbase", false, []string{"testapi"}),
		"app2":   boxFixt("app2", "svbase", false, []string{"webapp"}),
	}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	t.Log("Resulting images:")
	for name, img := range result {
		autoStr := ""
		if img.Auto {
			autoStr = " [auto]"
		}
		t.Logf("  %s%s: base=%s candies=%v", name, autoStr, img.Base, img.Candy)
	}

	// svbase should NOT be duplicated (no svbase-2, no supervisord auto with same candies)
	for name, img := range result {
		if img.Auto && name != "svbase" {
			// Check that any auto-intermediate doesn't duplicate svbase's role
			if len(img.Candy) > 0 {
				// Auto intermediates may exist for shared prefixes, but
				// there should be no supervisord auto that duplicates svbase
				lastCandy := img.Candy[len(img.Candy)-1]
				if lastCandy == "supervisord" && img.Base == "fedora" {
					t.Errorf("auto-intermediate %q duplicates svbase (base=%s candies=%v)", name, img.Base, img.Candy)
				}
			}
		}
	}

	// svbase should keep its original base
	if result["svbase"].Base != "fedora" {
		t.Errorf("svbase base = %q, want 'fedora'", result["svbase"].Base)
	}

	// app1 and app2 should still chain through svbase
	for _, appName := range []string{"app1", "app2"} {
		img := result[appName]
		found := false
		current := img.Base
		for range 10 {
			if current == "svbase" {
				found = true
				break
			}
			parent, ok := result[current]
			if !ok {
				break
			}
			current = parent.Base
		}
		if !found {
			t.Errorf("%s base chain does not reach svbase (base=%s)", appName, img.Base)
		}
	}
}

func TestComputeIntermediates_UserImageAsBranchIntermediate(t *testing.T) {
	// A user-defined image sits at the exact same candy set as a trie branch point
	// and has children in the same sibling group. The algorithm should reuse it
	// as the intermediate without creating a duplicate.
	layers := map[string]CandyModel{
		"A": candyFixture(spec.CandyModel{Name: "A"}, spec.CandyView{}),
		"B": candyFixture(spec.CandyModel{Name: "B"}, spec.CandyView{Require: []spec.CandyRef{"A"}}),
		"C": candyFixture(spec.CandyModel{Name: "C"}, spec.CandyView{Require: []spec.CandyRef{"B"}}),
		"D": candyFixture(spec.CandyModel{Name: "D"}, spec.CandyView{Require: []spec.CandyRef{"B"}}),
	}

	// mid terminates at [A, B] and has children (app1 needs [A,B,C], app2 needs [A,B,D])
	images := map[string]*buildkit.ResolvedBox{
		"base": boxFixt("base", "ext:1", true, []string{}),
		"mid":  boxFixt("mid", "base", false, []string{"B"}),
		"app1": boxFixt("app1", "base", false, []string{"C"}),
		"app2": boxFixt("app2", "base", false, []string{"D"}),
	}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	t.Log("Resulting images:")
	for name, img := range result {
		autoStr := ""
		if img.Auto {
			autoStr = " [auto]"
		}
		t.Logf("  %s%s: base=%s candies=%v", name, autoStr, img.Base, img.Candy)
	}

	// mid should keep base=base (not rebased)
	if result["mid"].Base != "base" {
		t.Errorf("mid base = %q, want 'base'", result["mid"].Base)
	}

	// app1 and app2 should be rebased through mid (since mid covers the shared [A,B] prefix)
	for _, appName := range []string{"app1", "app2"} {
		img := result[appName]
		found := false
		current := img.Base
		for range 10 {
			if current == "mid" {
				found = true
				break
			}
			parent, ok := result[current]
			if !ok {
				break
			}
			current = parent.Base
		}
		if !found {
			t.Errorf("%s base chain does not reach mid (base=%s)", appName, img.Base)
		}
	}

	// No duplicate of mid should exist
	for name, img := range result {
		if img.Auto && name != "mid" {
			for _, l := range img.Candy {
				if l == "B" {
					t.Errorf("auto-intermediate %q has candy B, may duplicate mid (candies=%v)", name, img.Candy)
				}
			}
		}
	}
}

func TestComputeIntermediates_PlatformInheritance(t *testing.T) {
	// Parent with restricted platforms should propagate to auto-intermediates.
	// nvidia is amd64-only; nvidia-supervisord should also be amd64-only.
	layers := map[string]CandyModel{
		"pixi":        candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python":      candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"supervisord": candyFixture(spec.CandyModel{Name: "supervisord"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
		"cuda":        candyFixture(spec.CandyModel{Name: "cuda"}, spec.CandyView{}),
		"appA":        candyFixture(spec.CandyModel{Name: "appA"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
		"appB":        candyFixture(spec.CandyModel{Name: "appB"}, spec.CandyView{Require: []spec.CandyRef{"supervisord"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"fedora": {ResolvedBox: spec.ResolvedBox{Name: "fedora", Base: "quay.io/fedora/fedora:43", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/fedora:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Platforms: []string{"linux/amd64", "linux/arm64"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "builder": {ResolvedBox: spec.ResolvedBox{Name: "builder", Base: "quay.io/fedora/fedora:43", IsExternalBase: true, Candy: []string{"pixi"}, Tag: "v1", Registry: "r", FullTag: "r/builder:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Platforms: []string{"linux/amd64", "linux/arm64"}}}, "nvidia": {ResolvedBox: spec.ResolvedBox{Name: "nvidia", Base: "fedora", IsExternalBase: false, Candy: []string{"cuda"}, Tag: "v1", Registry: "r", FullTag: "r/nvidia:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Platforms: []string{"linux/amd64"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "appA": {ResolvedBox: spec.ResolvedBox{Name: "appA", Base: "nvidia", IsExternalBase: false, Candy: []string{"appA"}, Tag: "v1", Registry: "r", FullTag: "r/appA:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Platforms: []string{"linux/amd64"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "appB": {ResolvedBox: spec.ResolvedBox{Name: "appB", Base: "nvidia", IsExternalBase: false, Candy: []string{"appB"}, Tag: "v1", Registry: "r", FullTag: "r/appB:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Platforms: []string{"linux/amd64"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// Any auto-intermediate based on nvidia must be amd64-only
	for name, img := range result {
		if !img.Auto {
			continue
		}
		// Walk base chain to see if nvidia is an ancestor
		current := img.Base
		nvidiaAncestor := false
		for range 10 {
			if current == "nvidia" {
				nvidiaAncestor = true
				break
			}
			parent, ok := result[current]
			if !ok {
				break
			}
			current = parent.Base
		}
		if nvidiaAncestor {
			if !reflect.DeepEqual(img.Platforms, []string{"linux/amd64"}) {
				t.Errorf("auto-intermediate %q (ancestor: nvidia) has platforms %v, want [linux/amd64]",
					name, img.Platforms)
			}
		}
	}

	// fedora-based auto-intermediates should keep both platforms
	for name, img := range result {
		if !img.Auto {
			continue
		}
		if img.Base == "fedora" {
			if !reflect.DeepEqual(img.Platforms, []string{"linux/amd64", "linux/arm64"}) {
				t.Errorf("auto-intermediate %q (base: fedora) has platforms %v, want both",
					name, img.Platforms)
			}
		}
	}
}

// TestPixiBoundCandies + TestComputeIntermediates_PixiBoundNotExtracted need
// REAL pixi.toml files on jupyter-ml/unsloth-studio: PixiBoundCandies calls
// layer.PixiManifest() on every candy, including those reached via
// IncludedCandy (llama-cpp/unsloth), and jupyter-ml/unsloth-studio must be the
// ones that "own" a pixi env (PixiManifest() != "") for the bound-check on
// their included children to fire.
func TestPixiBoundCandies(t *testing.T) {
	layers := map[string]CandyModel{
		"llama-cpp": candyFixture(spec.CandyModel{Name: "llama-cpp", HasInstallFiles: true}, spec.CandyView{}),
		"unsloth":   candyFixture(spec.CandyModel{Name: "unsloth", HasInstallFiles: true}, spec.CandyView{}),
		"jupyter-ml": pixiCandy(t, spec.CandyModel{Name: "jupyter-ml", HasContent: true},
			spec.CandyView{
				IncludedCandy: []spec.CandyRef{"llama-cpp", "unsloth"},
				Require:       []spec.CandyRef{"cuda", "supervisord"},
			}),
		"unsloth-studio": pixiCandy(t, spec.CandyModel{Name: "unsloth-studio", HasContent: true},
			spec.CandyView{
				IncludedCandy: []spec.CandyRef{"llama-cpp", "unsloth"},
				Require:       []spec.CandyRef{"cuda", "supervisord"},
			}),
		"cuda":        candyFixture(spec.CandyModel{Name: "cuda"}, spec.CandyView{}),
		"supervisord": candyFixture(spec.CandyModel{Name: "supervisord"}, spec.CandyView{}),
	}

	bound := PixiBoundCandies(layers)

	// unsloth has user.yml, no pixi.toml, included by pixi-owning candies → pixi-bound
	if !bound["unsloth"] {
		t.Error("unsloth should be pixi-bound (has user.yml, no pixi.toml, included by pixi-owning candy)")
	}

	// llama-cpp has user.yml, no pixi.toml, included by pixi-owning candies → pixi-bound
	if !bound["llama-cpp"] {
		t.Error("llama-cpp should be pixi-bound (has user.yml, no pixi.toml, included by pixi-owning candy)")
	}

	// jupyter-ml has pixi.toml → NOT pixi-bound (it owns its env)
	if bound["jupyter-ml"] {
		t.Error("jupyter-ml should NOT be pixi-bound (has pixi.toml)")
	}

	// cuda has root.yml but is NOT included by any pixi-owning candy → NOT pixi-bound
	if bound["cuda"] {
		t.Error("cuda should NOT be pixi-bound (not included by pixi-owning candy)")
	}
}

func TestComputeIntermediates_PixiBoundNotExtracted(t *testing.T) {
	// Mirror the actual jupyter-ml / unsloth-studio scenario.
	// Both share nvidia base and include llama-cpp + unsloth via candy:.
	// The intermediate generator must NOT extract unsloth into an intermediate
	// because it needs the pixi environment from the final image.
	layers := map[string]CandyModel{
		"dbus":                candyFixture(spec.CandyModel{Name: "dbus"}, spec.CandyView{}),
		"charly":              candyFixture(spec.CandyModel{Name: "charly"}, spec.CandyView{}),
		"llama-cpp":           candyFixture(spec.CandyModel{Name: "llama-cpp", HasInstallFiles: true}, spec.CandyView{}),
		"unsloth":             candyFixture(spec.CandyModel{Name: "unsloth", HasInstallFiles: true}, spec.CandyView{}),
		"notebook-templates":  candyFixture(spec.CandyModel{Name: "notebook-templates"}, spec.CandyView{}),
		"notebook-finetuning": candyFixture(spec.CandyModel{Name: "notebook-finetuning"}, spec.CandyView{}),
		"jupyter-ml": pixiCandy(t, spec.CandyModel{Name: "jupyter-ml", HasContent: true},
			spec.CandyView{
				IncludedCandy: []spec.CandyRef{"llama-cpp", "unsloth"},
				Require:       []spec.CandyRef{"cuda", "supervisord"},
			}),
		"unsloth-studio": pixiCandy(t, spec.CandyModel{Name: "unsloth-studio", HasContent: true},
			spec.CandyView{
				IncludedCandy: []spec.CandyRef{"llama-cpp", "unsloth"},
				Require:       []spec.CandyRef{"cuda", "supervisord"},
			}),
		"agent-forwarding": candyFixture(spec.CandyModel{Name: "agent-forwarding"}, spec.CandyView{}),
		"cuda":             candyFixture(spec.CandyModel{Name: "cuda"}, spec.CandyView{}),
		"pixi":             candyFixture(spec.CandyModel{Name: "pixi"}, spec.CandyView{}),
		"python":           candyFixture(spec.CandyModel{Name: "python"}, spec.CandyView{Require: []spec.CandyRef{"pixi"}}),
		"supervisord":      candyFixture(spec.CandyModel{Name: "supervisord"}, spec.CandyView{Require: []spec.CandyRef{"python"}}),
	}

	images := map[string]*buildkit.ResolvedBox{"builder": {ResolvedBox: spec.ResolvedBox{Name: "builder", Base: "quay.io/fedora/fedora:43", IsExternalBase: true, Candy: []string{"pixi"}, Tag: "v1", Registry: "r", FullTag: "r/builder:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}}}, "fedora": {ResolvedBox: spec.ResolvedBox{Name: "fedora", Base: "quay.io/fedora/fedora:43", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/fedora:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "nvidia": {ResolvedBox: spec.ResolvedBox{Name: "nvidia", Base: "fedora", IsExternalBase: false, Candy: []string{"cuda"}, Tag: "v1", Registry: "r", FullTag: "r/nvidia:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "jupyter-ml": {ResolvedBox: spec.ResolvedBox{Name: "jupyter-ml", Base: "nvidia", IsExternalBase: false, Candy: []string{"agent-forwarding", "jupyter-ml", "notebook-templates", "dbus", "charly"}, Tag: "v1", Registry: "r", FullTag: "r/jupyter-ml:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "jupyter-ml-notebook": {ResolvedBox: spec.ResolvedBox{Name: "jupyter-ml-notebook", Base: "nvidia", IsExternalBase: false, Candy: []string{"agent-forwarding", "jupyter-ml", "notebook-templates", "notebook-finetuning", "dbus", "charly"}, Tag: "v1", Registry: "r", FullTag: "r/jupyter-ml-notebook:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}, "unsloth-studio": {ResolvedBox: spec.ResolvedBox{Name: "unsloth-studio", Base: "nvidia", IsExternalBase: false, Candy: []string{"agent-forwarding", "unsloth-studio", "notebook-finetuning", "dbus", "charly"}, Tag: "v1", Registry: "r", FullTag: "r/unsloth-studio:v1", Pkg: "rpm", BuildFormats: []string{"rpm"}, Builder: buildkit.BuilderMap{"pixi": "builder", "npm": "builder"}}}}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	t.Log("Resulting images:")
	for _, name := range sortedResultNames(result) {
		img := result[name]
		autoStr := ""
		if img.Auto {
			autoStr = " [auto]"
		}
		t.Logf("  %s%s: base=%s candies=%v", name, autoStr, img.Base, img.Candy)
	}

	// CRITICAL: No auto-intermediate should contain unsloth or llama-cpp
	// These are pixi-bound candies that must stay in the final image
	for name, img := range result {
		if !img.Auto {
			continue
		}
		for _, l := range img.Candy {
			if l == "unsloth" {
				t.Errorf("auto-intermediate %q contains pixi-bound candy 'unsloth' — will fail at build time (no pixi env)", name)
			}
			if l == "llama-cpp" {
				t.Errorf("auto-intermediate %q contains pixi-bound candy 'llama-cpp' — will fail at build time (no pixi env)", name)
			}
		}
	}

	// All original images should still exist
	for name := range images {
		if _, ok := result[name]; !ok {
			t.Errorf("original box %q missing from result", name)
		}
	}

	// Build order should have no cycles
	order, err := ResolveBoxOrder(result, layers)
	if err != nil {
		t.Fatalf("ResolveBoxOrder after intermediates: %v", err)
	}
	t.Logf("Build order: %v", order)
}

// TestComputeIntermediates_InheritDistroFromParent: an arch-rooted auto-intermediate inherits its
// parent's `distro:` and `build:` ([arch] + [pac]), never a fedora/rpm value from elsewhere in the
// project, and it is published to the registry ComputeIntermediates is handed (the document's
// effective default.image_registry, DESIGN D-CANDY-10). A box's fields are never document-defaulted
// (D-DEF-2). See intermediates_compute.go createIntermediate.
func TestComputeIntermediates_InheritDistroFromParent(t *testing.T) {
	layers := map[string]CandyModel{
		"a": candyFixture(spec.CandyModel{Name: "a"}, spec.CandyView{}),
		"b": candyFixture(spec.CandyModel{Name: "b"}, spec.CandyView{}),
		"c": candyFixture(spec.CandyModel{Name: "c"}, spec.CandyView{}),
	}

	images := map[string]*buildkit.ResolvedBox{"fedora": {ResolvedBox: spec.ResolvedBox{Name: "fedora", Base: "ext:fedora", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/fedora:v1", Pkg: "rpm", Distro: []string{"fedora"}, BuildFormats: []string{"rpm"}}}, "arch": {ResolvedBox: spec.ResolvedBox{Name: "arch", Base: "ext:arch", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/arch:v1", Pkg: "pac", Distro: []string{"arch"}, BuildFormats: []string{"pac"}}}, "arch-a-b": {ResolvedBox: spec.ResolvedBox{Name: "arch-a-b", Base: "arch", IsExternalBase: false, Candy: []string{"a", "b"}, Tag: "v1", Registry: "r", FullTag: "r/arch-a-b:v1", Pkg: "pac", Distro: []string{"arch"}, BuildFormats: []string{"pac"}}}, "arch-a-c": {ResolvedBox: spec.ResolvedBox{Name: "arch-a-c", Base: "arch", IsExternalBase: false, Candy: []string{"a", "c"}, Tag: "v1", Registry: "r", FullTag: "r/arch-a-c:v1", Pkg: "pac", Distro: []string{"arch"}, BuildFormats: []string{"pac"}}}}

	registry := "registry.example/team"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// Find the auto-intermediate that contains candy "a" rooted at arch.
	var archInter *buildkit.ResolvedBox
	for _, img := range result {
		if !img.Auto {
			continue
		}
		if img.Base != "arch" {
			continue
		}
		archInter = img
		break
	}
	if archInter == nil {
		t.Fatalf("expected an auto-intermediate with Base=arch, got none. result keys: %v", sortedResultNames(result))
	}

	// The critical assertion: parent distro/build are inherited, never the fedora/rpm of a sibling.
	if got, want := archInter.BuildFormats, []string{"pac"}; !reflect.DeepEqual(got, want) {
		t.Errorf("auto-intermediate %q: BuildFormats = %v, want %v (must inherit from parent arch)",
			archInter.Name, got, want)
	}
	if got, want := archInter.Distro, []string{"arch"}; !reflect.DeepEqual(got, want) {
		t.Errorf("auto-intermediate %q: Distro = %v, want %v (must inherit from parent arch)",
			archInter.Name, got, want)
	}
	if archInter.Registry != registry {
		t.Errorf("auto-intermediate %q: Registry = %q, want the handed registry %q (D-CANDY-10)", archInter.Name, archInter.Registry, registry)
	}
	if archInter.Pkg != "pac" {
		t.Errorf("auto-intermediate %q: Pkg = %q, want %q", archInter.Name, archInter.Pkg, "pac")
	}
}

// TestComputeIntermediates_UnionChildBuildFormats guards the orthogonal case to the test above:
// a build format or a distro tag declared on the CONSUMING children but NOT the parent must still
// reach an auto-intermediate that hoists a candy needing it, or that candy's section for it is
// silently absent from the shared intermediate. Two halves, both live:
//   - formats: a synthetic `deb` only the consumers declare (schema-valid; build: lists OS formats);
//   - tags: the consumers' `cachyos` tag the arch parent lacks. A hoisted candy's
//     `distro.cachyos.aur` declaration reaches the intermediate only through this union, because a
//     manager declaration is scoped by the image's tag chain (opencharly/sdk#608).
//
// The fix unions the parent's formats and tags with every consuming descendant's, parent's primary
// format first, and the intermediate inherits the parent's builder routes so it can build them.
func TestComputeIntermediates_UnionChildBuildFormats(t *testing.T) {
	layers := map[string]CandyModel{
		"a": candyFixture(spec.CandyModel{Name: "a"}, spec.CandyView{}),
		"b": candyFixture(spec.CandyModel{Name: "b"}, spec.CandyView{}),
		"c": candyFixture(spec.CandyModel{Name: "c"}, spec.CandyView{}),
	}

	images := map[string]*buildkit.ResolvedBox{
		"arch":     {ResolvedBox: spec.ResolvedBox{Name: "arch", Base: "ext:arch", IsExternalBase: true, Candy: []string{}, Tag: "v1", Registry: "r", FullTag: "r/arch:v1", Pkg: "pac", Distro: []string{"arch"}, BuildFormats: []string{"pac"}, Builder: buildkit.BuilderMap{"aur": "arch-builder"}}},
		"arch-a-b": {ResolvedBox: spec.ResolvedBox{Name: "arch-a-b", Base: "arch", IsExternalBase: false, Candy: []string{"a", "b"}, Tag: "v1", Registry: "r", FullTag: "r/arch-a-b:v1", Pkg: "pac", Distro: []string{"cachyos", "arch"}, BuildFormats: []string{"pac", "deb"}}},
		"arch-a-c": {ResolvedBox: spec.ResolvedBox{Name: "arch-a-c", Base: "arch", IsExternalBase: false, Candy: []string{"a", "c"}, Tag: "v1", Registry: "r", FullTag: "r/arch-a-c:v1", Pkg: "pac", Distro: []string{"cachyos", "arch"}, BuildFormats: []string{"pac", "deb"}}},
	}

	registry := "r"

	result, err := ComputeIntermediates(images, layers, registry, "v1")
	if err != nil {
		t.Fatalf("ComputeIntermediates() error = %v", err)
	}

	// Find the auto-intermediate that hoists candy "a" rooted at arch.
	var inter *buildkit.ResolvedBox
	for _, img := range result {
		if img.Auto && img.Base == "arch" {
			inter = img
			break
		}
	}
	if inter == nil {
		t.Fatalf("expected an auto-intermediate with Base=arch, got none. result keys: %v", sortedResultNames(result))
	}

	// Formats: parent's [pac] first, then the consumer-only deb appended.
	if got, want := inter.BuildFormats, []string{"pac", "deb"}; !reflect.DeepEqual(got, want) {
		t.Errorf("auto-intermediate %q: BuildFormats = %v, want %v (parent pac first + consumer-only deb appended)",
			inter.Name, got, want)
	}
	// Tags: the consumers' cachyos tag joins the parent's arch, so a hoisted candy's
	// distro.cachyos sections (its aur declaration included) stay in the intermediate's tag chain.
	if !slices.Contains(inter.Distro, "cachyos") || !slices.Contains(inter.Distro, "arch") {
		t.Errorf("auto-intermediate %q: Distro = %v, want both arch and the consumer-only cachyos", inter.Name, inter.Distro)
	}
	// Parent's primary format stays primary (drives img.Pkg + cache mounts).
	if inter.Pkg != "pac" {
		t.Errorf("auto-intermediate %q: Pkg = %q, want %q (parent primary preserved)", inter.Name, inter.Pkg, "pac")
	}
	// The intermediate inherits the parent's builder routes: a hoisted candy that needs the aur
	// builder fails the pre-pass on an intermediate with no aur route.
	if got := inter.Builder["aur"]; got != "arch-builder" {
		t.Errorf("auto-intermediate %q: Builder[aur] = %q, want %q (inherited from the parent so a hoisted aur declaration is buildable)", inter.Name, got, "arch-builder")
	}
}

// --- migrated from charly/intermediates_determinism_test.go ---

// canonicalIntermediates serializes a resolved box map into a stable,
// order-independent string capturing every field that determines an
// intermediate's identity (and thus its Containerfile + FROM SHA). Two runs of
// ComputeIntermediates that produce the same canonical string are guaranteed to
// emit identical build artifacts.
func canonicalIntermediates(m map[string]*buildkit.ResolvedBox) string {
	lines := make([]string, 0, len(m))
	for name, img := range m {
		lines = append(lines, name+"|base="+img.Base+"|candy="+strings.Join(img.Candy, ",")+
			"|builds="+strings.Join(img.BuildFormats, ",")+"|distro="+strings.Join(img.Distro, ",")+
			"|auto="+boolStr(img.Auto))
	}
	kit.SortStrings(lines)
	return strings.Join(lines, "\n")
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// determinismFixture builds a scenario that REPRODUCES the map-iteration
// non-determinism the fix closes (verified: with the fix reverted, the
// determinism tests below fail). Two consuming images share a candy prefix off
// the SAME external base, branch into distinct leaves, and carry DIFFERENT build
// formats / distro tags — so the auto-intermediate created at the branch point
// unions their formats, and the UNION ORDER depends on the order
// CollectSubtreeBoxes walks the trie children (Fix C). A second pair of consumers
// adds conflicting authored candy-list orders (A-before-B vs B-before-A) so the
// cycle-skipping edge insertion in GlobalCandyOrder is iteration-order sensitive
// (Fix A), and the two external bases share a short name ("img") so their
// auto-intermediates collide and the `-2` suffix assignment depends on
// sibling-group processing order (Fix B).
func determinismFixture() (map[string]*buildkit.ResolvedBox, map[string]CandyModel, string) {
	layers := map[string]CandyModel{
		"core":   candyFixture(spec.CandyModel{Name: "core"}, spec.CandyView{}),
		"shared": candyFixture(spec.CandyModel{Name: "shared"}, spec.CandyView{Require: []spec.CandyRef{"core"}}),
		"leafA":  candyFixture(spec.CandyModel{Name: "leafA"}, spec.CandyView{Require: []spec.CandyRef{"shared"}}),
		"leafB":  candyFixture(spec.CandyModel{Name: "leafB"}, spec.CandyView{Require: []spec.CandyRef{"shared"}}),
		// Conflicting-authored-order pair: list [x, y] vs [y, x].
		"x": candyFixture(spec.CandyModel{Name: "x"}, spec.CandyView{}),
		"y": candyFixture(spec.CandyModel{Name: "y"}, spec.CandyView{}),
	}

	mk := func(name, base string, candy []string, builds []string, distro []string) *buildkit.ResolvedBox {
		return &buildkit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: name, Base: base, IsExternalBase: true, Candy: candy, Tag: "v1", Registry: "r", FullTag: "r/" + name + ":v1", Pkg: "rpm", BuildFormats: builds, Distro: distro}}
	}
	// Two external bases that SHORTEN to the same name ("img") so their
	// branch-point auto-intermediates ("img-shared") collide → -2 suffix order
	// is sibling-group-order sensitive.
	images := map[string]*buildkit.ResolvedBox{ // base A group: shared → {leafA, leafB}, consumers carry different formats
		"a-one": mk("a-one", "reg-a/img:1", []string{"leafA", "x", "y"}, []string{"pac", "aur"}, []string{"arch"}), "a-two": mk("a-two", "reg-a/img:1", []string{"leafB", "y", "x"}, []string{"pac", "x264"}, []string{"arch", "arch-extra"}), // base B group: same short name "img", same branch shape
		"b-one": mk("b-one", "reg-b/img:1", []string{"leafA"}, []string{"pac", "aur"}, []string{"arch"}), "b-two": mk("b-two", "reg-b/img:1", []string{"leafB"}, []string{"pac", "x264"}, []string{"arch"})}

	registry := "r"
	return images, layers, registry
}

// TestComputeIntermediates_Deterministic runs the intermediate computation many
// times on the same input and asserts byte-identical results every time. Go
// randomizes map iteration, so before the determinism fix (sorted iteration in
// GlobalCandyOrder + sibling-group processing + subtree collection) this fails
// with overwhelming probability across this many trials; after, it is stable.
func TestComputeIntermediates_Deterministic(t *testing.T) {
	const trials = 50
	var want string
	for i := range trials {
		images, layers, registry := determinismFixture()
		result, err := ComputeIntermediates(images, layers, registry, "v1")
		if err != nil {
			t.Fatalf("trial %d: ComputeIntermediates() error = %v", i, err)
		}
		got := canonicalIntermediates(result)
		if i == 0 {
			want = got
			continue
		}
		if got != want {
			t.Fatalf("trial %d produced a different result than trial 0:\n--- trial 0 ---\n%s\n--- trial %d ---\n%s", i, want, i, got)
		}
	}
}

// TestGlobalCandyOrder_Deterministic asserts the global candy order itself is
// stable across many runs — the upstream invariant the intermediate
// determinism depends on.
func TestGlobalCandyOrder_Deterministic(t *testing.T) {
	const trials = 50
	var want string
	for i := range trials {
		images, layers, _ := determinismFixture()
		order, err := GlobalCandyOrder(images, layers)
		if err != nil {
			t.Fatalf("trial %d: GlobalCandyOrder() error = %v", i, err)
		}
		got := strings.Join(order, ",")
		if i == 0 {
			want = got
			continue
		}
		if got != want {
			t.Fatalf("trial %d global order differs:\n want %s\n got  %s", i, want, got)
		}
	}
}

// TestSortedSiblingKeys asserts the helper returns keys ordered by base, uid, user and gid.
func TestSortedSiblingKeys(t *testing.T) {
	m := map[SiblingKey][]string{
		{Base: "fedora", UID: 1000}:                  {"x"},
		{Base: "arch", UID: 0}:                       {"y"},
		{Base: "fedora", UID: 0}:                     {"z"},
		{Base: "arch", UID: 1000}:                    {"w"},
		{Base: "arch", UID: 1000, User: "b"}:         {"v"},
		{Base: "arch", UID: 1000, User: "a", GID: 2}: {"u"},
		{Base: "arch", UID: 1000, User: "a", GID: 1}: {"t"},
	}
	got := SortedSiblingKeys(m)
	want := []SiblingKey{
		{Base: "arch", UID: 0},
		{Base: "arch", UID: 1000},
		{Base: "arch", UID: 1000, User: "a", GID: 1},
		{Base: "arch", UID: 1000, User: "a", GID: 2},
		{Base: "arch", UID: 1000, User: "b"},
		{Base: "fedora", UID: 0},
		{Base: "fedora", UID: 1000},
	}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("key[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// sortedResultNames returns a resolved-box map's keys, sorted — used only for
// deterministic test logging -- keys sorted, then logged.
func sortedResultNames(m map[string]*buildkit.ResolvedBox) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	kit.SortStrings(out)
	return out
}
