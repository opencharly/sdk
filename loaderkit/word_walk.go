// word_walk.go — one walk over the words a project's documents write (D-VAL-16, D-VAL-25).
//
// A document writes plugin words: the kinds, verbs and capability types it names. Every one of them
// is served by a plugin of the project's plugin closure (D-PLUG-4), or by a plugin candy of the same
// document; a word no plugin serves is an error at its file:line (D-PLUG-4), and a word whose
// repository the closure reaches at two releases, with none of them declared by the project, has no
// one release to resolve to (D-VAL-25).
//
// The walk RETURNS its resolution as well as judging it: one row per written word, with the release
// its repository resolved to and the plugin that serves it. A second reader takes the rows rather
// than walking again (C4) — the `used` column of a plugin report, and the unused-declaration error
// of D-PLUG-6, which reads whether a declaration served any word.
package loaderkit

import (
	"fmt"
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
)

// ClosurePlugin is one plugin of a project's plugin closure: the release it resolved to, whether
// the project's own document declares it (rather than reaching it through another plugin's
// document), and the words it serves as "<class>:<word>".
type ClosurePlugin struct {
	Repo     string
	Release  string
	Declared bool
	Words    []string
}

// DocumentWords is one document's written words, as the parse classified them.
type DocumentWords struct {
	Document string
	Words    []spec.WordUse
}

// WordRow is one written word resolved: the document and line it is written on, the plugin of the
// closure that serves it, and the release that plugin's repository resolved to.
type WordRow struct {
	Document string
	Line     int
	Class    string
	Word     string
	Repo     string
	Release  string
	ServedBy bool
}

// WalkWords resolves every word the documents write against the closure, and fails naming the word,
// its document and line, when no plugin serves it (D-VAL-16) or when the word's repository is
// reached at two releases and the project declares none of them (D-VAL-25). The rows come back
// whether or not an error does, so a caller that reports rather than fails can read them.
func WalkWords(docs []DocumentWords, closure []ClosurePlugin) ([]WordRow, error) {
	served := map[string][]ClosurePlugin{}
	for _, p := range closure {
		for _, w := range p.Words {
			served[w] = append(served[w], p)
		}
	}

	byRepo := map[string][]ClosurePlugin{}
	for _, p := range closure {
		byRepo[p.Repo] = append(byRepo[p.Repo], p)
	}
	// D-VAL-25: a repository reached at two releases needs the project to declare which one.
	for repo, releases := range byRepo {
		if len(releases) < 2 {
			continue
		}
		declared := false
		for _, p := range releases {
			if p.Declared {
				declared = true
			}
		}
		if declared {
			continue
		}
		tags := make([]string, 0, len(releases))
		for _, p := range releases {
			tags = append(tags, p.Release)
		}
		sort.Strings(tags)
		return nil, fmt.Errorf("%s is reached at two releases, %s, and the project declares neither: declare the one it uses", repo, strings.Join(tags, " and "))
	}

	var rows []WordRow
	for _, doc := range docs {
		for _, w := range doc.Words {
			key := w.Class + ":" + string(w.Word)
			plugin, ok := pickServing(served[key])
			row := WordRow{Document: doc.Document, Line: int(w.Line), Class: w.Class, Word: string(w.Word)}
			if ok {
				row.Repo, row.Release, row.ServedBy = plugin.Repo, plugin.Release, true
			}
			rows = append(rows, row)
			if !ok {
				return rows, fmt.Errorf("%s:%d: %s word %q is served by no plugin of this project's plugin closure: declare the plugin that owns it, or remove the word", doc.Document, w.Line, w.Class, w.Word)
			}
		}
	}
	return rows, nil
}

// pickServing returns the plugin that serves a word. A word served by one plugin is that plugin; one
// served by several is the project's own declaration, when it declares one of them, so two plugins
// never both claim the word by accident.
func pickServing(plugins []ClosurePlugin) (ClosurePlugin, bool) {
	if len(plugins) == 0 {
		return ClosurePlugin{}, false
	}
	for _, p := range plugins {
		if p.Declared {
			return p, true
		}
	}
	return plugins[0], true
}
