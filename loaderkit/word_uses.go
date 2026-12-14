package loaderkit

import (
	"cmp"
	"slices"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// wordUses collects the plugin words a document writes, each with its line (spec.WordUse), as the
// parse classifies them. A nil collector records nothing: a step sequence outside a document
// (DesugarSteps) has no line in a project to report.
type wordUses struct{ list []spec.WordUse }

// add records the word written at key, under its provider class.
func (w *wordUses) add(class string, key *yaml.Node) {
	if w == nil {
		return
	}
	w.list = append(w.list, spec.WordUse{Class: class, Word: spec.Word(key.Value), Line: spec.Line(key.Line)})
}

// inDocumentOrder returns the collected words by line: the parse descends into a node's members
// after its steps, so it does not meet them in the order the document writes them.
func (w *wordUses) inDocumentOrder() []spec.WordUse {
	slices.SortStableFunc(w.list, func(a, b spec.WordUse) int { return cmp.Compare(a.Line, b.Line) })
	return w.list
}
