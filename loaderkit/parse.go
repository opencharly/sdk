// Package loaderkit is the importable form of charly's unified-config PARSE — the parse half of
// LoadUnified relocated out of charly core (P6). It decomposes one node-form YAML document into
// the generic, sdk-expressible spec.ParsedProject the host MATERIALIZES into the typed
// *spec.UnifiedFile. Shared by the loader plugin candy (candy/plugin-loader, its OpLoad) and, during
// the transition, by charly core — the SAME parse, one copy (R3), the way sdk/kit is the one
// copy of the check walk.
//
// The parse consults ONLY spec vocabulary (CUE-sourced) + yaml + host-threaded kind-recognition
// DATA (Threaded) — never the provider registry directly. The registry is core fabric; the host
// snapshots which words it recognizes (kinds / deploy substrates / structural / scalar-sugar
// primaries) into Threaded before the parse, and the re-entrant connect-then-reload re-parses
// with an updated snapshot. That keeps the parse a kind-blind mechanism (boundary law clause D).
package loaderkit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// The per-document PARSE seam interface (spec.DocParser) + the host-threaded kind-recognition
// DATA (spec.Threaded) are the CONTRACT — they live in sdk/spec (alongside the generated
// #ParsedProject / #LoadedProject wire types) so the host and the loader plugin reference them
// without importing each other. loaderkit is the ONE implementation of the parse. The former
// in-loaderkit DefaultParser died in K1 (the compiled-in candy/plugin-loader is the sole parser,
// registered at init before any load; a nil parser is a FATAL host-side, never a silent fallback).

// reserved-word sets, CUE-sourced spec vocab (never a registry query).
//
// The #ResourceKind set is NOT here: it is asked of the contract at every consult
// (spec.ResourceKindSet()), so the parse and the contract cannot hold two derivations of one
// vocabulary — see resource_kind_live_test.go, which makes the vocabulary move and asks the parse.
var (
	stepKeywordSet  = sliceSet(spec.StepKeywords)
	docDirectiveSet = sliceSet(spec.DocDirectives)
	kindWordSet     = sliceSet(spec.KindWords)
)

func sliceSet(ss []string) map[string]bool {
	m := make(map[string]bool, len(ss))
	for _, s := range ss {
		m[s] = true
	}
	return m
}

// memberDisc is the ONE Threaded-fed MEMBER-discriminator classification (Cutover C task 0,
// parser review 8a): clause-D DATA only — the CUE-derived resource kinds ∪ the threaded external
// structural kinds ∪ the threaded external deploy substrates. The three former drift-prone
// spellings (classifyKind's asChild arm, parseNode's parent-allow check, IsResourceDisc's fold
// set) all consume THIS function, so a member classifies identically at every consult site —
// an external-structural child under an external-structural parent classifies (the 8a bug:
// the child arm never consulted t.StructuralKinds — dies here).
func memberDisc(word string, t spec.Threaded) bool {
	return spec.ResourceKindSet()[word] || t.StructuralKinds[word] || t.DeploySubstrates[word]
}

// classifyKind reports whether k is a recognized KIND word in this position. At the top level
// every registered/threaded kind + external deploy substrate classifies; as a member child the
// ONE member classification (memberDisc) decides — resource kinds, structural kinds, and deploy
// substrates alike.
func classifyKind(k string, asChild bool, t spec.Threaded) bool {
	// `kind:candy` is RESERVED for the candy — the node with no kind key (DESIGN §2) — so it is
	// never an authored discriminator; the default node supplies it (defaultCandyDisc).
	if !asChild && k == "candy" {
		return false
	}
	if asChild {
		return memberDisc(k, t)
	}
	if kindWordSet[k] || stepKeywordSet[k] {
		return kindWordSet[k]
	}
	if t.Kinds[k] {
		return true
	}
	return memberDisc(k, t)
}

// ParseDoc decomposes a node-form document mapping into its reserved directives + the generic
// spec.ParsedProject (its top-level entity nodes, each with the opaque JSON body the host
// materializes). Faithful port of core's parseNodeTree + genericNodeToParsed.
func ParseDoc(doc *yaml.Node, t spec.Threaded) (directives map[string]*yaml.Node, pp spec.ParsedProject, err error) {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 {
		doc = doc.Content[0]
	}
	if doc.Kind != yaml.MappingNode {
		return nil, pp, fmt.Errorf("node-form document: expected a top-level mapping, got yaml kind %v", doc.Kind)
	}
	directives = map[string]*yaml.Node{}
	// A single document's top-level node names are GLOBALLY UNIQUE.
	seen := map[string]string{}
	words := &wordUses{}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		key, val := doc.Content[i], doc.Content[i+1]
		if docDirectiveSet[key.Value] {
			directives[key.Value] = val
			continue
		}
		pn, e := parseNode(key.Value, val, false, t, words)
		if e != nil {
			return nil, spec.ParsedProject{}, e
		}
		if prior, dup := seen[pn.Name]; dup {
			return nil, spec.ParsedProject{}, fmt.Errorf("node %q: duplicate top-level entity name (already declared as a %q node) — a single document's top-level node names are globally unique; rename one (keep the user-facing deploy name, suffix the template)", pn.Name, prior)
		}
		seen[pn.Name] = pn.Disc
		pp.Nodes = append(pp.Nodes, pn)
	}
	pp.Words = words.inDocumentOrder()
	return directives, pp, nil
}

// nodeChildPair is one key/value pair of a node mapping (the value under `name:`). An alias, so the
// two walkers that build such slices agree by construction rather than by a second declaration.
type nodeChildPair = struct{ k, v *yaml.Node }

// unclassifiedKeys renders the keys a node carried that parseNode could NOT classify as a kind, for
// the no-kind rejection's message: at most maxListed of them, and a readable phrase when the node
// has no keys at all. It lives outside parseNode to keep that function's cyclomatic complexity
// inside the budget (.golangci.yml gocyclo min-complexity: 30) — the message is diagnostics, and
// diagnostics must not be what tips a hot function over the lint gate.
func unclassifiedKeys(pairs []nodeChildPair) string {
	const maxListed = 6
	if len(pairs) == 0 {
		return "the node is empty"
	}
	keys := make([]string, 0, len(pairs))
	for _, p := range pairs {
		keys = append(keys, fmt.Sprintf("%q", p.k.Value))
	}
	if len(keys) > maxListed {
		keys = append(keys[:maxListed], fmt.Sprintf("+%d more", len(keys)-maxListed))
	}
	return strings.Join(keys, ", ")
}

// parseNode builds a spec.ParsedNode from a node mapping (the value under `name:`). asChild is
// true when the node is a member of another node (vs top-level).
func parseNode(name string, m *yaml.Node, asChild bool, t spec.Threaded, words *wordUses) (spec.ParsedNode, error) {
	if m.Kind == yaml.DocumentNode && len(m.Content) == 1 {
		m = m.Content[0]
	}
	if m.Kind != yaml.MappingNode {
		return spec.ParsedNode{}, fmt.Errorf("node %q: expected a mapping value, got yaml kind %v", name, m.Kind)
	}
	var disc string
	var discValue *yaml.Node
	var memberPairs []nodeChildPair
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, val := m.Content[i], m.Content[i+1]
		if classifyKind(key.Value, asChild, t) {
			if disc != "" {
				return spec.ParsedNode{}, fmt.Errorf("node %q: two kind discriminators (%q and %q) — an entity has exactly one, and a member child must not be NAMED like a kind word", name, disc, key.Value)
			}
			disc, discValue = key.Value, val
			words.add("kind", key)
			continue
		}
		memberPairs = append(memberPairs, nodeChildPair{key, val})
	}
	if disc == "" {
		// DESIGN: the candy is the default node, selected when no kind key is written (D-PAT-3).
		// `description:` is what every node carries (D-KIND-3), so it tells a candy from a node
		// whose keys name no entity at all, which keeps the diagnostic below.
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == "description" {
				disc, discValue, memberPairs = "candy", m, nil
				break
			}
		}
	}
	if disc == "" {
		// Name the keys that were treated as members, and state BOTH documented causes instead of
		// asserting one. This parse cannot tell them apart, and asserting the wrong one is not
		// hypothetical: an entity keyed on an out-of-process plugin kind (`examplestructkind`) whose
		// provider had not been registered was reported as the retired named-child shape — a hint
		// (`charly migrate`) that cannot fix a missing provider — and that misdirection cost a full
		// session to see past (opencharly/opencharly#437).
		return spec.ParsedNode{}, fmt.Errorf("node %q: no kind discriminator — none of its keys (%s) is a recognized kind, so it declares no entity. Either a key names an OUT-OF-PROCESS plugin kind whose provider is not registered — loading a provider binary is not by itself enough, the kind word must reach the threaded kind set — or the node is a leftover named child whose collections and steps now live INLINE in the kind value; for the latter run: charly migrate", name, unclassifiedKeys(memberPairs))
	}
	if discValue != nil {
		recordVerbWords(discValue, t, words)
	}
	body, err := entityBodyJSON(name, discValue)
	if err != nil {
		return spec.ParsedNode{}, err
	}
	pn := spec.ParsedNode{Name: name, Disc: disc, Body: body}
	// Cutover C task 0 — the parse PRESERVES the authored depth (indentation IS the intent):
	// an entity-kind key INSIDE the disc value body is an IN-SUBSTRATE member of that substrate
	// (deployed into its venue), so it parses as a member child OF THIS NODE — recursively —
	// exactly like a deploy-level sibling does; the substrate's closed-schema gates stop seeing
	// the member keys because every body EMITTER (discValue / EntityBodyJSON) omits keys the
	// member tree owns, while the authored body here keeps them as the position channel the fold
	// stamps Member.Position from. A key BESIDE the disc (a sibling of the kind key) is a
	// DEPLOY-LEVEL member (brought up alongside). One rule at every depth.
	//
	// memberDisc(disc) is the ONE parent-allow classification (8a): a deployable resource kind,
	// an external structural plugin kind, or an external deploy substrate may nest members.
	memberNames := map[string]bool{}
	appendChild := func(child spec.ParsedNode) error {
		if memberNames[child.Name] {
			return fmt.Errorf("node %q (kind %q): duplicate member name %q — a node's member children (in-body and deploy-level alike) are globally unique within the node", name, disc, child.Name)
		}
		memberNames[child.Name] = true
		pn.Children = append(pn.Children, &child)
		return nil
	}
	allowMembers := memberDisc(disc, t)
	// In-substrate members first — the parent-disc guard (#222) with the REFINED two-rule scan:
	// the scan fires ONLY where member nesting is MEANINGFUL — a DEPLOY-SUBSTRATE body or a
	// STRUCTURAL body (nestingKinds = t.DeploySubstrates ∪ t.StructuralKinds, data-driven from
	// Threaded, zero hardcoded words). An arbitrary resource-kind body (a check/candy/box body)
	// has a CLOSED schema and never scans; its members are DEPLOY-LEVEL siblings only (the
	// memberPairs loop below).
	//
	// SUBSTRATE parent (vm/pod/local/kubernetes) — the entity-keyed value-shape scan
	// (discEntityPairs/isEntityValue) MINUS the substrate's DECLARED body fields
	// (t.DeployDeclaredFields — the #Deploy-schema channel, the substrate twin of the structural
	// rule below, fed by the host from the registered schema): a declared field (iterate, plan,
	// record, disk_size, ram, ...) is DATA even when its VALUE SHAPE would classify as an
	// in-substrate member — the pod body's `iterate:` carrying an `agent:` kind-word key (the
	// canonical ADE-iterate-bed regression, sdk #221 class) — and a declared field's value is
	// NEVER looked inside. A substrate word with NO declared schema threaded keeps the plain
	// value-shape scan (the documented no-declared-schema fallback).
	//
	// STRUCTURAL parent (an F5 structural kind, e.g. group) — the KEY rule: an in-body key is a
	// member iff the KEY ITSELF is a memberDisc word, minus the kind's DECLARED input-schema
	// fields (t.StructuralDeclaredFields — the registered #XInput body fields the host threads).
	// A non-kind key is opaque data whose value is NEVER looked inside (no transitive recursion —
	// the `iterate:`-carrying-`agent:` collision class dies here); a kind-word key that IS a
	// declared field stays data. A kind with NO declared schema threaded falls back to every
	// kind-word key being a member (the documented, tested fallback).
	// A CORE resource kind (spec.ResourceKinds — the deployable kinds whose #Node arm nests a
	// sub-entity child) is ALWAYS a substrate parent: its in-body members are classified by the
	// value-shape scan below, never by the structural key rule. Threading alone cannot decide
	// this — t.DeploySubstrates is filled from the host's out-of-process deploy providers (plus
	// the parse-time prescan), so before those connect a core word like `vm` is absent from it
	// while still being a StructuralKind; the structural key rule then skips every in-body member
	// (a member's KEY is its own name, never a kind word), leaving the member key in the body for
	// a closed #<Kind>Value gate to reject.
	if t.DeploySubstrates[disc] || spec.ResourceKindSet()[disc] {
		deployDeclared := threadedDeclaredFields(t.DeployDeclaredFields, disc)
		for _, c := range discEntityPairs(discValue, t) {
			if deployDeclared[c.k.Value] {
				continue // a declared #Deploy field is DATA — never look inside its value
			}
			child, err := parseNode(c.k.Value, c.v, true, t, words)
			if err != nil {
				return spec.ParsedNode{}, err
			}
			if err := appendChild(child); err != nil {
				return spec.ParsedNode{}, err
			}
		}
	} else if t.StructuralKinds[disc] {
		children, err := structuralMembers(disc, discValue, t, words)
		if err != nil {
			return spec.ParsedNode{}, err
		}
		for i := range children {
			if err := appendChild(children[i]); err != nil {
				return spec.ParsedNode{}, err
			}
		}
	}
	// Deploy-level siblings second: entity keys beside the disc key, in authored order.
	for _, c := range memberPairs {
		if !allowMembers {
			return spec.ParsedNode{}, fmt.Errorf("node %q (kind %q): child %q is not allowed — only deployable kinds (pod/vm/kubernetes/local/group) or an external structural plugin kind nest sub-entity members; an old-shape data/step child must be migrated (run: charly migrate)", name, disc, c.k.Value)
		}
		child, err := parseNode(c.k.Value, c.v, true, t, words)
		if err != nil {
			return spec.ParsedNode{}, err
		}
		if err := appendChild(child); err != nil {
			return spec.ParsedNode{}, err
		}
	}
	return pn, nil
}

// structuralMembers scans a structural kind's body for in-body member children: a key that is a
// memberDisc word, is not a declared field, and whose value is a mapping. A member child is a node,
// and a node is a mapping (DESIGN §11.2 rule 3); a key whose value is not a mapping is the body's
// own FIELD even when its name is a kind word (source's `os: <os-node>`), so it stays in the body
// for the schema gate to judge.
func structuralMembers(disc string, discValue *yaml.Node, t spec.Threaded, words *wordUses) ([]spec.ParsedNode, error) {
	if discValue == nil || discValue.Kind != yaml.MappingNode {
		return nil, nil
	}
	declared := threadedDeclaredFields(t.StructuralDeclaredFields, disc)
	var out []spec.ParsedNode
	for i := 0; i+1 < len(discValue.Content); i += 2 {
		k, v := discValue.Content[i], discValue.Content[i+1]
		if !memberDisc(k.Value, t) || declared[k.Value] || v.Kind != yaml.MappingNode {
			continue // opaque data (never look inside v) — or a declared field → data
		}
		child, err := parseNode(k.Value, v, true, t, words)
		if err != nil {
			return nil, err
		}
		out = append(out, child)
	}
	return out, nil
}

// discEntityPairs returns the ENTITY-keyed pairs of a disc value body — the in-substrate member
// candidates: a pair whose value is a mapping that carries a kind discriminator (memberDisc —
// the ONE member classification). Data fields (scalars, sequences, mappings of non-kind keys)
// never classify, so the body's own data travels untouched. Consulted ONLY under the
// parent-disc guard (the caller scans bodies of kinds that nest members — deploy substrates
// and external structural kinds) — never inside an arbitrary resource-kind body whose closed
// schema may define fields colliding with kind words.
func discEntityPairs(discValue *yaml.Node, t spec.Threaded) []struct{ k, v *yaml.Node } {
	if discValue == nil || discValue.Kind != yaml.MappingNode {
		return nil
	}
	var out []nodeChildPair
	for i := 0; i+1 < len(discValue.Content); i += 2 {
		k, v := discValue.Content[i], discValue.Content[i+1]
		if isEntityValue(v, t) {
			out = append(out, nodeChildPair{k, v})
		}
	}
	return out
}

// isEntityValue reports whether a body value parses as an entity node: a mapping carrying a
// member-discriminator key (memberDisc). The SAME rule the node level applies to a member
// child's own mapping — the key is the member's NAME, the disc lives inside its value.
func isEntityValue(v *yaml.Node, t spec.Threaded) bool {
	if v == nil || v.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(v.Content); i += 2 {
		if memberDisc(v.Content[i].Value, t) {
			return true
		}
	}
	return false
}

// entityBodyJSON serializes a node's kind-value mapping to the opaque JSON body the host fold
// consumes — the SAME yaml→map→JSON transform core's entityBodyJSON used (R3).
func entityBodyJSON(name string, discValue *yaml.Node) (json.RawMessage, error) {
	if discValue == nil || discValue.Kind != yaml.MappingNode {
		// An empty/scalar body → an empty mapping, matching core's entityBodyMapping.
		return json.RawMessage("{}"), nil
	}
	yamlBytes, err := yaml.Marshal(discValue)
	if err != nil {
		return nil, fmt.Errorf("node %q: marshal: %w", name, err)
	}
	var asMap any
	if err := yaml.Unmarshal(yamlBytes, &asMap); err != nil {
		return nil, fmt.Errorf("node %q: reparse: %w", name, err)
	}
	j, err := json.Marshal(asMap)
	if err != nil {
		return nil, fmt.Errorf("node %q: to json: %w", name, err)
	}
	return j, nil
}

// recordVerbWords records the verb word of every check step under an entity body, so core
// resolves the plugin that owns it (D-PLUG-7). A step is written one way (D-VERB-5): nothing
// here changes it, and the schema judges it.
func recordVerbWords(n *yaml.Node, t spec.Threaded, words *wordUses) {
	switch n.Kind {
	case yaml.SequenceNode:
		for _, c := range n.Content {
			recordVerbWords(c, t, words)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i].Value, n.Content[i+1]
			if classifyKind(k, true, t) {
				continue // a member node records its own words when it is parsed
			}
			if k == "step" && v.Kind == yaml.SequenceNode {
				for _, step := range v.Content {
					recordCheckVerb(step, words)
				}
			}
			recordVerbWords(v, t, words)
		}
	}
}

// recordCheckVerb records a check step's verb: the key its arm does not own.
func recordCheckVerb(step *yaml.Node, words *wordUses) {
	if step.Kind != yaml.MappingNode || kit.MappingChild(step, string(spec.KwCheck)) == nil {
		return
	}
	for i := 0; i+1 < len(step.Content); i += 2 {
		if !slices.Contains(spec.StepArmKeys[spec.KwCheck], step.Content[i].Value) {
			words.add("verb", step.Content[i])
		}
	}
}
