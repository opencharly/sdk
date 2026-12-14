package deploykit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// testResolvedBox returns a ResolvedBox suitable for feeding the task
// emitters. Uses a hand-built fedora/rpm DistroDef (the real embedded
// build-vocabulary cache_mount for rpm, from charly/charly.yml) with
// UID/GID 1000 — no charly.yml load needed, this package is sdk-only.
func testResolvedBox() *buildkit.ResolvedBox {
	return &buildkit.ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "test-img", User: "user", UID: 1000, GID: 1000, Home: "/home/user", Pkg: "rpm", BuildFormats: []string{"rpm"}, Tags: []string{"all", "rpm"}}, DistroDef: &spec.ResolvedDistro{
		Format: map[string]*spec.Format{
			"rpm": {
				CacheMount: []spec.CacheMount{
					{Dst: "/var/cache/libdnf5", Sharing: "locked"},
				},
			},
		},
	}}
}

// --- Variable substitution ---

func TestTaskSubstAutoExports(t *testing.T) {
	img := testResolvedBox()
	cases := []struct {
		in, want string
	}{
		{"${USER}", "user"},
		{"${UID}", "1000"},
		{"${GID}", "1000"},
		{"${HOME}", "/home/user"},
		{"hello ${USER}!", "hello user!"},
		{"${UNKNOWN}", "${UNKNOWN}"}, // left alone
		{"${USER}/${HOME}", "user//home/user"},
	}
	for _, c := range cases {
		got := TaskSubstAutoExports(c.in, img)
		if got != c.want {
			t.Errorf("TaskSubstAutoExports(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTaskUnresolvedRefs(t *testing.T) {
	known := TaskKnownNames(map[string]string{"MY_VAR": "x"})
	refs := TaskUnresolvedRefs("${MY_VAR}/${USER}/${MISSING}/${NOPE}", known)
	if len(refs) != 2 {
		t.Fatalf("expected 2 unresolved, got %d: %v", len(refs), refs)
	}
	// Order preserved, duplicates deduped
	if refs[0] != "MISSING" || refs[1] != "NOPE" {
		t.Errorf("unresolved = %v, want [MISSING NOPE]", refs)
	}
}

// --- User resolution ---

func TestResolveUserSpec(t *testing.T) {
	img := testResolvedBox()
	cases := []struct {
		in, wantDirective, wantChown string
	}{
		{"", "0", ""},
		{"root", "0", ""},
		{"0", "0", ""},
		{"${USER}", "1000", "1000:1000"},
		{"1000:1000", "1000:1000", "1000:1000"},
		{"500", "500", "500:500"},
		{"postgres", "postgres", "postgres:postgres"},
	}
	for _, c := range cases {
		gotDir, gotCh := ResolveUserSpec(c.in, img)
		if gotDir != c.wantDirective || gotCh != c.wantChown {
			t.Errorf("ResolveUserSpec(%q) = (%q, %q), want (%q, %q)",
				c.in, gotDir, gotCh, c.wantDirective, c.wantChown)
		}
	}
}

// --- Inline content staging ---

func TestStageInlineContent_Idempotent(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, ".build", "img")
	ctx := ".build/img"

	rel1, err := StageInlineContent(buildDir, ctx, "lyr", "hello\n")
	if err != nil {
		t.Fatalf("stage 1: %v", err)
	}
	rel2, err := StageInlineContent(buildDir, ctx, "lyr", "hello\n")
	if err != nil {
		t.Fatalf("stage 2: %v", err)
	}
	if rel1 != rel2 {
		t.Errorf("non-idempotent path: %q vs %q", rel1, rel2)
	}
	if !strings.HasPrefix(rel1, ".build/img/_inline/lyr/") {
		t.Errorf("bad rel path: %q", rel1)
	}
	// Different content → different hash
	rel3, err := StageInlineContent(buildDir, ctx, "lyr", "different\n")
	if err != nil {
		t.Fatalf("stage 3: %v", err)
	}
	if rel3 == rel1 {
		t.Error("different content should produce different hash path")
	}
	// File actually exists
	abs := filepath.Join(dir, rel1)
	data, err := os.ReadFile(abs)
	if err != nil {
		t.Fatalf("reading staged file: %v", err)
	}
	if string(data) != "hello\n" {
		t.Errorf("staged content mismatch: %q", data)
	}
}

// --- Emitters ---

// --- emitVarsEnv ---

func TestEmitVarsEnv_AlwaysEmitsArch(t *testing.T) {
	var b strings.Builder
	EmitVarsEnv(&b, nil)
	out := b.String()
	if !strings.Contains(out, "ARG TARGETARCH") {
		t.Errorf("expected ARG TARGETARCH:\n%s", out)
	}
	if !strings.Contains(out, "ENV ARCH=${TARGETARCH}") {
		t.Errorf("expected ENV ARCH=${TARGETARCH}:\n%s", out)
	}
}

func TestEmitVarsEnv_SortedKeys(t *testing.T) {
	var b strings.Builder
	EmitVarsEnv(&b, map[string]string{"ZETA": "z", "ALPHA": "a", "MIDDLE": "m"})
	out := b.String()
	idxA := strings.Index(out, "ENV ALPHA")
	idxM := strings.Index(out, "ENV MIDDLE")
	idxZ := strings.Index(out, "ENV ZETA")
	if idxA >= idxM || idxM >= idxZ {
		t.Errorf("vars should be emitted in sorted order:\n%s", out)
	}
}

// --- EmitTasks orchestrator (relocated from charly/tasks_test.go, #55 cone-render Unit A:
// these exercise deploykit.Generator.EmitTasks directly — the render engine lives here, so the
// coverage lives here too; charly's toDeploykit() wrapper was production-dead and deleted). ---

// --- EmitTasks plugin-verb DISPATCH via the EmitPluginOp seam (relocated intent from the 4
// charly MIXED tests, #55 cone-render Unit A). The charly tests wired EmitPluginOp to the
// (production-dead) core provider registry; the LIVE dispatch behavior — EmitTasks routes a
// non-command plugin verb to the EmitPluginOp seam and splices the returned fragment (verbatim
// when ActScript=false, EmitCmd-wrapped when ActScript=true) — lives HERE in deploykit.EmitTasks,
// and candy/plugin-build wires the real seam (InvokeProvider(OpEmit)). A STUB seam proves the
// dispatch+splice without any provider registry. The act verbs' fragment CONTENT (package→dnf,
// unix-group→groupadd) is a SEPARATE per-act-plugin coverage concern (flagged follow-up). ---
