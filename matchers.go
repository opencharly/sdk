package sdk

import (
	"github.com/opencharly/spec/matchers"
	"github.com/opencharly/spec/spec"
)

// matchers.go — the matcher vocabulary for out-of-tree verb plugins, which import only the
// sdk. A matcher is exactly one comparison (D-VERB-3); spec/matchers evaluates it.

// Matcher is one comparison.
type Matcher = spec.Matcher

// Match returns nil when value satisfies the matcher.
var Match = matchers.Match

// MatchValueString renders a matcher's stored value as a string.
var MatchValueString = matchers.ValueString
