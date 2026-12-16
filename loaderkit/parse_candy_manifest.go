package loaderkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"

	"go.yaml.in/yaml/v4"
)

// parse_candy_manifest.go — the candy-MANIFEST parse MECHANISM (K-wave 2 cone R1, A2 unit 2),
// relocated verbatim from charly/layers.go's parseCandyYAML + singleCandyMappingNode +
// rejectLegacyCandyKeys + rejectUnknownCandyTopLevelKeys + looksLikeDistroOrFormatKey.
//
// WHY IT MOVED. It is the parseDoc every candy scan injects — ScanCandyManifest's and
// ScanRemoteCandy's `parseDoc` parameter. While it lived in charly core, ANY caller of those two
// mechanisms had to round-trip to the host for the parse, which is why candy/plugin-build reached
// `buildengine-scan-remote` for every remote repo it scanned. The apparent blocker was the
// bootstrap-critical clause-B buildCandy factory the node-form branch called.
//
// That blocker was DISPROVEN by measurement, not argued away. The node-form branch ran
// parsedNodeToGeneric(pn) -> buildCandy(gn) -> decodeNodeValue(gn) -> genericToParsedNode(gn) ->
// DecodeNodeValue(pn') — a pn -> genericNode -> pn ROUND TRIP whose only net effects are the
// DecodeNodeValue and the name stamp. An RDD spike compared the two over the whole real corpus
// (324 candy manifests across candy/ and box/): 321 node-form manifests plus all 3 error paths,
// BYTE-IDENTICAL, zero diffs. So the mechanism needs the registered DocParser + the registry-derived
// Threaded snapshot + the CUE entity decoder — all of which are already in this package or arrive as
// parameters — and never the B bootstrap root.
//
// buildCandy / candyIsImage THEMSELVES stay in charly core: their genuine clause-B consumers are the
// discovered-candy pre-check and foldCandyKind, a DIFFERENT call path this move does not touch.
//
// The vocabulary the shape guard consults is a PARAMETER (spec.CandyVocab) rather than the pair of
// process-global caches it was in core. A compiled-in plugin shares the host's process, so package
// globals would have appeared to work while silently coupling two modules through mutable state and
// failing open for an out-of-process placement; passing the value keeps the mechanism honest in both
// placements.

// ParseCandyManifest reads and unmarshals a candy manifest file. Strict schema:
//   - Empty / comment-only file → zero-value spec.Candy.
//   - Single top-level `candy:` key → decode its body as the candy body (canonical form).
//   - `candy:` + other top-level keys → error (ambiguous shape).
//   - Multi-document stream → error (the candy manifest is not a deploy file).
//   - Flat form (no `candy:` wrapper) → error with migration hint.
//
// Beside the candy it returns every kind and verb word the manifest writes, each with its line
// (spec.WordUse), whichever of the forms above recognized it.
// t is the registry-derived kind-recognition snapshot the node-form parse needs; vocab is the build
// vocabulary the misplaced-section shape guard consults (a zero value fails the guard OPEN — no
// false positives — exactly as an unregistered vocabulary did in core).
func ParseCandyManifest(path string, t spec.Threaded, vocab spec.CandyVocab) (*spec.CandyYAML, []spec.WordUse, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}

	// Empty / comment-only guard.
	if strings.TrimSpace(string(data)) == "" {
		return &spec.CandyYAML{}, nil, nil
	}

	// Parse the stream down to its single top-level mapping node (or nil for an
	// all-comment/null file → zero-value candy body).
	inner, err := SingleCandyMappingNode(path, data)
	if err != nil {
		return nil, nil, err
	}
	if inner == nil {
		return &spec.CandyYAML{}, nil, nil
	}

	// Unified node-form: one or more name-first nodes `<name>: {candy: …, <children>}`.
	// (The `candy` discriminator is NESTED under the node name, so the kind-keyed branch below —
	// which looks for a TOP-LEVEL `candy:` key — won't match.) A STACKED manifest carries a candy
	// node PLUS sibling kind entities (`skill:`/`hook:`/`marketplace:` — the plugins→candies
	// migration): find the candy node among them and return ITS body — the discovered-candy scan
	// enumerates candies; the sibling entities are resolved by the full load path (ParseDoc).
	if len(inner.Content) >= 2 {
		// ParseDoc failed — most commonly an EMPTY Threaded snapshot in a resolver context before
		// the provider registry is loaded, so kind classification cannot recognize the candy
		// discriminator. The "charly.yml is everything at once" contract says a project file
		// (version/repo/import/discover + entity nodes) must still yield its candy nodes, so a
		// direct scan replaces it (candyFromFlatScan).
		if _, pp, perr := ParseDoc(inner, t); perr == nil {
			if c, ok, derr := candyFromParsedNodes(path, pp); ok || derr != nil {
				return c, pp.Words, derr
			}
		} else {
			words := &wordUses{}
			if c, ok, derr := candyFromFlatScan(path, inner, t, vocab, words); ok || derr != nil {
				return c, words.inDocumentOrder(), derr
			}
		}
	}

	words := &wordUses{}
	c, err := candyFromKindKeyedForm(path, inner, t, vocab, words)
	return c, words.inDocumentOrder(), err
}

// candyFromParsedNodes returns the FIRST `candy:`-discriminated node of a ParseDoc result, decoded
// into spec.CandyYAML (ok=false when the document carries no candy node). Decode-ONLY at load (fast,
// runs on every invocation): the full closed-schema CUE validation (CalVer/enum/unknown-key checks)
// runs at `charly box validate`, not here.
func candyFromParsedNodes(path string, pp spec.ParsedProject) (*spec.CandyYAML, bool, error) {
	for i := range pp.Nodes {
		if pp.Nodes[i].Disc != "candy" {
			continue
		}
		// The closed #Candy field set is the gate on every route: a node-form candy is checked
		// against it here, as a legacy body is, so a retired or typo'd key is named at load.
		if err := rejectCandyBodyKeysJSON(path, pp.Nodes[i].Body); err != nil {
			return nil, false, err
		}
		var c spec.CandyYAML
		if derr := DecodeNodeValue(pp.Nodes[i], &c); derr != nil {
			return nil, false, fmt.Errorf("%s: %w", path, derr)
		}
		// Name is the node KEY in node-form (the migration moves a legacy body `name:` up to the
		// key), so stamp it — the decoded body carries no `name:`.
		c.Name = pp.Nodes[i].Name
		return &c, true, nil
	}
	return nil, false, nil
}

// candyRetirement is the named-retirement diagnosis for a key a candy body no longer carries,
// shared by every manifest route so a retired field reads the same wherever it is found.
func candyRetirement(path, key string) error {
	switch key {
	case "depends":
		return fmt.Errorf("%s: candy manifest uses the removed `depends:` field — rename it to `require:`", path)
	case "directory":
		return fmt.Errorf("%s: candy manifest uses the removed `directory:` field — the candy directory is implicit", path)
	case "info":
		return fmt.Errorf("%s: candy manifest uses the removed `info:` field — use `description:`", path)
	case "version":
		return fmt.Errorf("%s: candy manifest uses the removed `version:` field — the version stamp is retired (the ref that fetched the candy is its version of record); delete the field", path)
	case "libvirt":
		return fmt.Errorf("%s: candy manifest uses the removed candy-level `libvirt:` field — its raw-XML snippets are retired (a `kind: vm` entity's own `libvirt:` block is the supported home)", path)
	case "localpkg":
		return fmt.Errorf("%s: candy manifest uses the removed `localpkg:` field — declare the native-package metadata under `packaging:`", path)
	case "from":
		return fmt.Errorf("%s: a candy BODY carries no `from:` — `from:` is a #Box (image) field; write the node form `<name>:` with `from:` under it for an image, or delete `from:`", path)
	}
	return nil
}

// rejectCandyBodyKeysJSON applies the candy field gate to a parsed node's body, the same gate a
// legacy body gets.
func rejectCandyBodyKeysJSON(path string, body []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return fmt.Errorf("%s: candy body: %w", path, err)
	}
	fields := candyBodyFields()
	var unknown []string
	for k := range m {
		if fields[k] || k == "from" {
			// `from:` is the box selector a node-form body carries (a box is a candy with
			// `from:`), so the box contract, not this gate, judges it.
			continue
		}
		if err := candyRetirement(path, k); err != nil {
			return err
		}
		unknown = append(unknown, k)
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("%s: candy has unknown top-level key(s) %v — almost always a plural/singular typo: use the SINGULAR form (task: not tasks:, var: not vars:, service: not services:), or remove the field; `charly candy params` prints the admitted set", path, unknown)
	}
	return nil
}

// candyFromFlatScan is the ParseDoc-FAILURE fallback: a direct scan of the top-level mapping for a
// node whose value is a mapping carrying a `candy:` key — the candy discriminator — without needing
// kind classification. It runs THE ONE desugar step, because the fallback is a different SHAPE SCAN,
// never a different PARSE: a candy node reached this way must get the SAME plan:/instrument: desugar
// the node-form path gets from parseNode. Without it the body is decoded RAW, the authored
// `<word>: <input>` plugin-verb sugar matches no #Op field, and the closed-schema CUE decode DROPS it
// — every authored plugin verb in the candy's plan silently disappears (sdk#323, reproduced in
// TestParseCandyManifest_ProjectFileFallbackDesugarsPlan). The fallback is live, not theoretical: any
// project file carrying the retired top-level `version:` scalar makes ParseDoc fail on that scalar
// node, which is exactly the shape TestParseCandyManifest_ProjectFileFallback pins.
func candyFromFlatScan(path string, inner *yaml.Node, t spec.Threaded, vocab spec.CandyVocab, words *wordUses) (*spec.CandyYAML, bool, error) {
	for i := 0; i+1 < len(inner.Content); i += 2 {
		nameNode, valNode := inner.Content[i], inner.Content[i+1]
		if valNode.Kind != yaml.MappingNode {
			continue
		}
		candyKey, candyBody := kit.MappingEntry(valNode, "candy")
		if candyBody == nil {
			continue
		}
		siblingWords(inner, i, t, words)
		words.add("kind", candyKey)
		recordVerbWords(candyBody, t, words)
		// The same field gate the other routes apply, on the scanned body.
		if err := rejectLegacyCandyKeys(path, candyBody, vocab); err != nil {
			return nil, false, err
		}
		if err := rejectUnknownCandyTopLevelKeys(path, candyBody); err != nil {
			return nil, false, err
		}
		var c spec.CandyYAML
		if derr := DecodeEntityViaCUE(candyBody, reflect.TypeOf(spec.CandyYAML{}), &c, path); derr != nil {
			return nil, false, fmt.Errorf("%s: %w", path, derr)
		}
		c.Name = nameNode.Value
		return &c, true, nil
	}
	return nil, false, nil
}

// siblingWords records the words of every node beside the candy node at skip that t can classify.
// The document parse fails as a whole, on one top-level scalar for instance, so each node is parsed
// by itself. A node whose kind t does not know has no kind word to record; the load's document parse
// reports it.
func siblingWords(inner *yaml.Node, skip int, t spec.Threaded, words *wordUses) {
	for i := 0; i+1 < len(inner.Content); i += 2 {
		if i == skip || inner.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		own := &wordUses{}
		if _, err := parseNode(inner.Content[i].Value, inner.Content[i+1], false, t, own); err == nil {
			words.list = append(words.list, own.list...)
		}
	}
}

// candyFromKindKeyedForm handles the canonical kind-keyed form — `candy:` as the SOLE top-level key —
// and returns the unrecognized-shape error when the document is neither that nor node-form.
func candyFromKindKeyedForm(path string, inner *yaml.Node, t spec.Threaded, vocab spec.CandyVocab, words *wordUses) (*spec.CandyYAML, error) {
	var keys []string
	candyIdx := -1
	for i := 0; i < len(inner.Content); i += 2 {
		k := inner.Content[i].Value
		keys = append(keys, k)
		if k == "candy" {
			candyIdx = i + 1
			words.add("kind", inner.Content[i])
		}
	}
	if candyIdx < 0 {
		// Neither node-form nor the `candy:` kind-keyed form — an unrecognized manifest.
		return nil, fmt.Errorf("%s: unrecognized candy manifest shape — expected node-form `<name>: {candy: …}` (or the `candy:` kind-keyed form)", path)
	}
	// Canonical kind-keyed form — `candy:` must be the only top-level key.
	if len(keys) != 1 {
		var other []string
		for _, k := range keys {
			if k != "candy" {
				other = append(other, k)
			}
		}
		return nil, fmt.Errorf("%s: ambiguous — `candy:` wrapper present AND other top-level keys %v (pick one form)", path, other)
	}
	// 2026-05 Calamares cutover: hard-fail on legacy field shapes.
	// Every legacy form has a one-shot remediation via `charly migrate`.
	body := inner.Content[candyIdx]
	if body != nil && body.Kind == yaml.MappingNode {
		if err := rejectLegacyCandyKeys(path, body, vocab); err != nil {
			return nil, err
		}
		// Load-time top-level typo-detection (CUE-decode is lenient and would silently drop a
		// plural/singular typo; full closed-schema validation is `charly box validate`'s job).
		if err := rejectUnknownCandyTopLevelKeys(path, body); err != nil {
			return nil, err
		}
		recordVerbWords(body, t, words)
	}
	var ly spec.CandyYAML
	if err := DecodeEntityViaCUE(body, reflect.TypeOf(spec.CandyYAML{}), &ly, path); err != nil {
		return nil, err
	}
	return &ly, nil
}

// SingleCandyMappingNode parses a candy manifest's bytes as a YAML multi-document stream and returns
// the single top-level mapping node (DocumentNode unwrapped). It returns (nil, nil) when the stream
// holds no non-empty document (an all-comment / null file → zero-value candy body), and errors on a
// multi-document stream or a non-mapping top level.
func SingleCandyMappingNode(path string, data []byte) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	var docs []yaml.Node
	for {
		var node yaml.Node
		if err := decoder.Decode(&node); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		// Skip empty (null-valued) docs.
		if node.Kind == 0 || (node.Kind == yaml.DocumentNode && (len(node.Content) == 0 || (len(node.Content) == 1 && node.Content[0].Tag == "!!null"))) {
			continue
		}
		docs = append(docs, node)
	}
	if len(docs) == 0 {
		return nil, nil
	}
	if len(docs) > 1 {
		return nil, fmt.Errorf("%s: the candy manifest is not a multi-document stream; deploy files belong in the unified charly.yml", path)
	}
	// Unwrap the DocumentNode wrapper.
	inner := &docs[0]
	if inner.Kind == yaml.DocumentNode && len(inner.Content) > 0 {
		inner = inner.Content[0]
	}
	if inner.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: top level must be a mapping (got kind=%v)", path, inner.Kind)
	}
	return inner, nil
}

// candyBodyFields is the admitted top-level key set of a candy BODY: the CLOSED `#Candy` schema's OWN
// field set projected from the compiled contract (cueKindDefs["candy"] → cueDefFields, the same
// contract-declared-field extraction the parse's declared-fields floor uses). ONE source — the
// schema — so the load-time field gate cannot drift from the thing it gates.
//
// It replaces a hand-maintained list of the same keys that had drifted BOTH ways, because nothing
// tied it to the schema it duplicated: that list still admitted four fields `#Candy` had retired
// (`version`, `from`, `libvirt`, `localpkg`) and it rejected five fields `#Candy` declares
// (`external_builder`, `skills`, `packaging`, `agent_provide`, `terminal_profile`) — so a legacy
// manifest using any of those five failed to load with a bogus plural/singular-typo message. A
// retired field now stops being admitted the moment the schema drops it, and a new field is
// admissible the moment the schema declares it.
//
// LAZY (sync.OnceValue) like the schema itself, so a command that parses no candy manifest pays
// nothing. It cannot be nil-where-a-map-is-needed: cueDefFields only returns nil for a def absent
// from the compiled schema, and sharedCueSchema panics on exactly that for every cueKindDefs word —
// a build-time invariant, never a runtime input.
var candyBodyFields = sync.OnceValue(func() map[string]bool {
	return cueDefFields(cueKindDefs["candy"])
})

// rejectUnknownCandyTopLevelKeys hard-errors on an unknown top-level candy key (a plural/singular
// typo). This is the load-time typo-detection the deleted CandyYAML.UnmarshalYAML used to do —
// CUE-decode is lenient and would silently drop the key. Comprehensive closed-schema validation is
// `charly box validate`. The admitted set IS the closed `#Candy` schema (candyBodyFields), so a field
// the schema dropped is refused here too and this gate has no vocabulary of its own; a REMOVED field
// whose retirement has a migration gets a named diagnosis from rejectLegacyCandyKeys, which runs
// first.
func rejectUnknownCandyTopLevelKeys(path string, body *yaml.Node) error {
	if body == nil || body.Kind != yaml.MappingNode {
		return nil
	}
	fields := candyBodyFields()
	var unknown []string
	for i := 0; i+1 < len(body.Content); i += 2 {
		key := body.Content[i].Value
		if fields[key] {
			continue
		}
		unknown = append(unknown, key)
	}
	if len(unknown) > 0 {
		return fmt.Errorf("%s: candy has unknown top-level key(s) %v — almost always a plural/singular typo: use the SINGULAR form (task: not tasks:, var: not vars:, candy: not layers:, env_provide: not env_provides:); a package format (rpm:/deb:/pac:/aur:) nests under the `distro:` map, never at the candy root", path, unknown)
	}
	return nil
}

// rejectLegacyCandyKeys is the candy-manifest shape guard: a removed field name
// (`depends`/`directory`/`info`/`version`/`libvirt`/`localpkg`, or `from:`, which is a #Box field)
// or a misplaced package-format / per-distro section at the candy root produces a clear error
// describing the current schema. Runs before standard YAML decoding so the user sees a precise
// message, not a generic "field not found". The format/distro vocabulary it recognizes is the
// DYNAMIC build vocabulary sourced from the embedded build vocabulary — no hardcoded format/distro
// list, so a newly-added format or distro is caught automatically.
//
// The named retirements here are the ones whose removal is NOT a typo and whose remedy is not
// obvious from the key alone, so the generic unknown-key message would misdirect. Every other
// retired field is refused by rejectUnknownCandyTopLevelKeys through the closed schema.
func rejectLegacyCandyKeys(path string, body *yaml.Node, vocab spec.CandyVocab) error {
	for i := 0; i+1 < len(body.Content); i += 2 {
		key := body.Content[i].Value
		if err := candyRetirement(path, key); err != nil {
			return err
		}
		// A package-format family key or a per-distro tag section at the candy ROOT belongs UNDER
		// the `distro:` map. The vocabulary is the embedded build vocabulary.
		if vocab.LooksLikeDistroOrFormatKey(key) {
			return fmt.Errorf("%s: candy manifest places `%s:` at the top level — package-format and per-distro sections nest under the `distro:` map", path, key)
		}
	}
	return nil
}
