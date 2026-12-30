package deploykit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// owned_content_test.go — the build kit's half of ops.OpContent (opencharly/sdk#598), across the render
// contract's split: the content kinds answer what a box owns, the envelope CARRIES the files
// (NewSpecResolvedBox), and the render STAGES them (EmitOwnedContent,
// with Config nil).
// is the kind plugin's and is tested there; here a recording fake stands in for the kind.

// contentFixture is a project whose repo root holds two candies under candy/<name>/ — `owner`, which the
// box composes, and `other`, which it does not — plus one file a kind will contribute.
type contentFixture struct {
	g    *Generator
	img  *ResolvedBox
	repo string
	body string // absolute path of the file the fake kind contributes
}

func newContentFixture(t *testing.T) *contentFixture {
	t.Helper()
	repo := t.TempDir()
	body := filepath.Join(repo, ".agents", "skills", "s", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(body, []byte("---\nname: s\ndescription: d — non-ASCII on purpose\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	candy := func(name string) CandyModel {
		return NewSpecCandyModel(spec.CandyModel{Name: name, SourceDir: filepath.Join(repo, "candy", name)}, spec.CandyView{Name: name})
	}
	g := &Generator{
		Dir:      repo,
		BuildDir: filepath.Join(repo, ".build"),
		Candies:  map[string]CandyModel{"owner": candy("owner"), "other": candy("other")},
		Config: &spec.Config{
			Box: spec.BoxMap{"app": spec.EncodeBox(spec.BoxConfig{Require: []spec.CandyRef{"owner"}})},
			PluginKinds: map[string]map[string]json.RawMessage{
				"skill": {"s": json.RawMessage(`{"owner":"owner"}`)},
			},
		},
	}
	img := &ResolvedBox{ResolvedBox: spec.ResolvedBox{Name: "app", UID: 1000, GID: 1000, Home: "/home/user"}}
	return &contentFixture{g: g, img: img, repo: repo, body: body}
}

// TestOwnedContent_NoContentEmitsNothing: a box with no owned content gets no COPY and no stage.
func TestOwnedContent_NoContentEmitsNothing(t *testing.T) {
	f := newContentFixture(t)
	var b strings.Builder
	if err := f.g.EmitOwnedContent(&b, "app", f.img); err != nil || b.Len() != 0 {
		t.Fatalf("emitted %q (%v) for a box with no owned content", b.String(), err)
	}
	if _, err := os.Stat(filepath.Join(f.g.BuildDir, contentStageDir)); !os.IsNotExist(err) {
		t.Fatalf("a stage was created for a box with no owned content (stat err %v)", err)
	}
}

// TestOwnedContentRequestFor_ProjectScope: with no box the request is the project's — every candy and
// every image — which is what `charly box validate` asks a kind to diagnose.
func TestOwnedContentRequestFor_ProjectScope(t *testing.T) {
	f := newContentFixture(t)
	req, err := OwnedContentRequestFor(f.g.Config, f.g.Candies, "skill", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if req.Box != "" || req.Home != "" || len(req.Candies) != 2 || req.Candies[0].Name != "other" || req.Candies[1].Name != "owner" {
		t.Fatalf("project-scope request = %+v, want no box, no user, every candy sorted", req)
	}
}
