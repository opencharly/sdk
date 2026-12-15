package loaderkit

import (
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

func doc(words ...spec.WordUse) DocumentWords {
	return DocumentWords{Document: "charly.yml", Words: words}
}

func use(class, word string, line int) spec.WordUse {
	return spec.WordUse{Class: class, Word: spec.Word(word), Line: spec.Line(line)}
}

func plugin(repo, release string, declared bool, words ...string) ClosurePlugin {
	return ClosurePlugin{Repo: repo, Release: release, Declared: declared, Words: words}
}

// A word served by a plugin of the closure resolves, and the row carries the release and the
// serving plugin: the two readers of the walk take these rows instead of walking again (C4).
func TestWalkWordsResolvesAServedWord(t *testing.T) {
	rows, err := WalkWords(
		[]DocumentWords{doc(use("kind", "pod", 7))},
		[]ClosurePlugin{plugin("opencharly/plugin-pod", "v2026.349.1200", false, "kind:pod")},
	)
	if err != nil {
		t.Fatalf("a served word must pass: %v", err)
	}
	want := WordRow{Document: "charly.yml", Line: 7, Class: "kind", Word: "pod", Repo: "opencharly/plugin-pod", Release: "v2026.349.1200", ServedBy: true}
	if len(rows) != 1 || rows[0] != want {
		t.Fatalf("rows = %+v, want one %+v", rows, want)
	}
}

// D-VAL-16: a word no plugin of the closure serves fails at its file:line, naming the word and its
// class, and the rows up to it come back so a reporting caller can render them.
func TestWalkWordsFailsAnUndeclaredWordAtItsLine(t *testing.T) {
	rows, err := WalkWords(
		[]DocumentWords{doc(use("kind", "pod", 3), use("verb", "teleport", 9))},
		[]ClosurePlugin{plugin("opencharly/plugin-pod", "v2026.349.1200", false, "kind:pod")},
	)
	if err == nil {
		t.Fatal("an undeclared word must fail")
	}
	for _, want := range []string{"charly.yml:9", `verb word "teleport"`, "plugin closure"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error must name %q: %v", want, err)
		}
	}
	if len(rows) != 2 || rows[1].ServedBy {
		t.Fatalf("the rows must carry every word read, the unserved one marked: %+v", rows)
	}
}

// D-VAL-25: a word whose repository is reached at two releases, with none declared by the project,
// has no one release to resolve to, and the error names the word, the plugins and both releases —
// the requirement's own list.
func TestWalkWordsFailsAWordResolvingToTwoReleases(t *testing.T) {
	_, err := WalkWords(
		[]DocumentWords{doc(use("kind", "pod", 1))},
		[]ClosurePlugin{
			plugin("opencharly/plugin-pod", "v2026.348.0900", false, "kind:pod"),
			plugin("opencharly/plugin-pod", "v2026.349.1200", false, "kind:pod"),
		},
	)
	if err == nil {
		t.Fatal("two releases with none declared must fail")
	}
	for _, want := range []string{
		"charly.yml:1", "kind word \"pod\"",
		"opencharly/plugin-pod@v2026.348.0900", "opencharly/plugin-pod@v2026.349.1200",
		"declare the one it uses",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error must name %q: %v", want, err)
		}
	}
}

// D-VAL-25 is per written word: a repository the closure carries at two releases that NO word
// resolves to says nothing about the words the document writes, so it must not fail the walk.
func TestWalkWordsIgnoresATwoReleaseRepositoryNoWordUses(t *testing.T) {
	rows, err := WalkWords(
		[]DocumentWords{doc(use("kind", "pod", 1))},
		[]ClosurePlugin{
			plugin("opencharly/plugin-pod", "v2026.349.1200", false, "kind:pod"),
			plugin("opencharly/plugin-spare", "v2026.348.0900", false, "verb:spare"),
			plugin("opencharly/plugin-spare", "v2026.349.1200", false, "verb:spare"),
		},
	)
	if err != nil {
		t.Fatalf("no word resolves to the two-release repository, so the walk must pass: %v", err)
	}
	if len(rows) != 1 || rows[0].Repo != "opencharly/plugin-pod" {
		t.Fatalf("rows = %+v, want the pod word only", rows)
	}
}

// The project's own declaration decides which release a word resolves to, so a second copy of a
// plugin reached transitively cannot take the word over.
func TestWalkWordsPrefersTheDeclaredRelease(t *testing.T) {
	rows, err := WalkWords(
		[]DocumentWords{doc(use("kind", "pod", 1))},
		[]ClosurePlugin{
			plugin("opencharly/plugin-pod", "v2026.348.0900", false, "kind:pod"),
			plugin("opencharly/plugin-pod", "v2026.349.1200", true, "kind:pod"),
		},
	)
	if err != nil {
		t.Fatalf("a declared release resolves the ambiguity: %v", err)
	}
	if rows[0].Release != "v2026.349.1200" {
		t.Fatalf("the row resolved to %s, want the declared v2026.349.1200", rows[0].Release)
	}
}

// A composed candy's words are judged against the project's closure too, which is what makes the
// walk safe for a released candy the user did not author.
func TestWalkWordsJudgesAComposedCandysWords(t *testing.T) {
	composed := DocumentWords{Document: "@github.com/opencharly/layer-openclaw/candy/openclaw", Words: []spec.WordUse{use("type", "endpoint", 12)}}
	if _, err := WalkWords([]DocumentWords{composed}, nil); err == nil {
		t.Fatal("a word no plugin serves must fail, whichever document writes it")
	}
	rows, err := WalkWords([]DocumentWords{composed}, []ClosurePlugin{plugin("opencharly/plugin-deploy-pod", "v2026.349.1200", true, "type:endpoint")})
	if err != nil {
		t.Fatalf("the project's closure serves it: %v", err)
	}
	if rows[0].Document != composed.Document || rows[0].Line != 12 {
		t.Fatalf("the row must name the composed document and its line: %+v", rows[0])
	}
}
