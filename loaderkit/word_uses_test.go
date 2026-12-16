package loaderkit

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// wordThreaded recognizes the kind words the documents of these tests write.
var wordThreaded = spec.Threaded{Kinds: map[string]bool{"candy": true, "skill": true}}

const wordCandyManifest = `demo:
    candy:
        description: a candy
        step:
            - check: the package is installed
              package: {name: ripgrep}
            - check: the binary runs
              command: {command: rg --version}
note:
    skill:
        description: a skill
`

// wordsOfManifest is what wordCandyManifest writes, in document order.
var wordsOfManifest = []spec.WordUse{
	{Class: "verb", Word: "package", Line: 5},
	{Class: "verb", Word: "command", Line: 7},
	{Class: "kind", Word: "skill", Line: 9},
}

// TestParseDocReportsEachWordWithItsLine pins DESIGN D-PLUG-4: the parse reports every kind and verb
// word a document writes with the line it is written on, in document order.
func TestParseDocReportsEachWordWithItsLine(t *testing.T) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(keyless(t, wordCandyManifest)), &doc); err != nil {
		t.Fatal(err)
	}
	_, pp, err := ParseDoc(&doc, wordThreaded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pp.Words, wordsOfManifest) {
		t.Errorf("words = %+v, want %+v", pp.Words, wordsOfManifest)
	}
}

// TestAScannedCandyCarriesItsManifestAndWords pins the same for the candy scan, which reads composed
// candies outside the document parse.
func TestAScannedCandyCarriesItsManifestAndWords(t *testing.T) {
	repo := t.TempDir()
	manifest := filepath.Join(repo, "charly.yml")
	if err := os.WriteFile(manifest, []byte(keyless(t, wordCandyManifest)), 0o644); err != nil {
		t.Fatal(err)
	}
	const ref = "github.com/opencharly/layer-demo"
	got, err := ScanRemoteCandy(repo, ref, map[string]bool{ref: true}, func(path string) (*spec.CandyYAML, []spec.WordUse, error) {
		return ParseCandyManifest(path, wordThreaded, spec.CandyVocab{})
	})
	if err != nil {
		t.Fatal(err)
	}
	if got[ref].Manifest != manifest {
		t.Errorf("manifest = %q, want %q", got[ref].Manifest, manifest)
	}
	if !reflect.DeepEqual(got[ref].Words, wordsOfManifest) {
		t.Errorf("words = %+v, want %+v", got[ref].Words, wordsOfManifest)
	}
}

// TestKeylessCandyReportsNoKindWord pins that a keyless candy writes no kind word — the node with
// no kind key is the default (D-PAT-3), so none exists to report, while its steps' verb words are
// still recorded.
func TestKeylessCandyReportsNoKindWord(t *testing.T) {
	for name, body := range map[string]string{
		// A keyless candy writes NO kind word: the node carrying no kind key is the default, so
		// none exists to report (D-PAT-3); its steps still report their verb words.
		"direct scan": "demo:\n    description: a candy\nother:\n    thing:\n        x: 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "charly.yml")
			if err := os.WriteFile(path, []byte(keyless(t, body)), 0o644); err != nil {
				t.Fatal(err)
			}
			_, words, err := ParseCandyManifest(path, spec.Threaded{}, spec.CandyVocab{})
			if err != nil {
				t.Fatal(err)
			}
			if len(words) != 0 {
				t.Errorf("a keyless candy reported kind words %+v, want none", words)
			}
		})
	}
}

// TestTheDirectScanReportsTheWordsBesideTheCandy pins it for a manifest the document parse refuses
// as a whole (a top-level scalar): the nodes beside the candy still report their words.
func TestTheDirectScanReportsTheWordsBesideTheCandy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charly.yml")
	body := "version: \"2026.1.1\"\n" + wordCandyManifest
	if err := os.WriteFile(path, []byte(keyless(t, body)), 0o644); err != nil {
		t.Fatal(err)
	}
	_, words, err := ParseCandyManifest(path, wordThreaded, spec.CandyVocab{})
	if err != nil {
		t.Fatal(err)
	}
	want := make([]spec.WordUse, 0, len(wordsOfManifest))
	for _, w := range wordsOfManifest {
		w.Line++
		want = append(want, w)
	}
	if !reflect.DeepEqual(words, want) {
		t.Errorf("words = %+v, want %+v", words, want)
	}
}
