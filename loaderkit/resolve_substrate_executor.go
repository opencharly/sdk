package loaderkit

// resolve_substrate_executor.go — the ONE substrate/resource OpResolve envelope (parser
// consolidation F1.1): every typed Resolve*ViaExecutor wrapper here and in
// resolve_via_executor.go / resolve_kind_entity_via_executor.go, plus the refs seam's
// resolveLocalViaPeer, dispatched the same reverse-channel `resolve` row on key kind:<word>
// with a typed request envelope. The generic helper below is their single
// implementation (R3 — the former 7 inline copies); the host twin (charly/substrate_template_
// resolve.go) keeps its own registry-side invoke for the compiled-in path but speaks the SAME
// SubstrateTemplateResolveRequest/Reply wire shape.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
)

// resolveSubstrateViaExecutor dispatches ONE substrate/resource template resolve over the plugin's
// reverse channel: marshals the typed request envelope and relays the `resolve` row to kind:<word> — the same plugin↔plugin dispatch candy/plugin-build's resolve legs use in production. word
// is the substrate word serving the resolve ("resource", or "local" — the substrate provider
// serves all its words indistinguishably). The RAW reply bytes return so the caller decodes its
// OWN typed reply — the per-kind reply envelope stays the caller's.
// The node input carries the caller's authored node identity and linked references; the
// substrate template request is the method body.
func resolveSubstrateViaExecutor(ctx context.Context, ex *sdk.Executor, word string, identity spec.Ref, reference map[string]spec.Resolved, input any) (json.RawMessage, error) {
	nodeIn, err := sdk.NewNodeInput(identity, reference, input)
	if err != nil {
		return nil, fmt.Errorf("%s resolve: %w", word, err)
	}
	return ex.Resolve(ctx, "kind:"+word, nodeIn)
}

// decodeResolveReply decodes a non-empty OpResolve reply into the typed reply envelope — the
// "len(res) > 0 → unmarshal" dance every resolve reply shares. An empty reply leaves into zeroed.
func decodeResolveReply[T any](res json.RawMessage, into *T, what string) error {
	if len(res) == 0 {
		return nil
	}
	if err := json.Unmarshal(res, into); err != nil {
		return fmt.Errorf("%s: decode reply: %w", what, err)
	}
	return nil
}
