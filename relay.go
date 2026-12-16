package sdk

// relay.go — the rows a plugin asks core to relay to another key (D-ROLE-3): one method of the
// method table for one registry key (`<role>:<word>`, D-ROLE-6). Core answers a host row itself and
// relays every other request to the key's owner; a plugin never calls another plugin directly
// (D-PROTO-11). Each request carries the D-PROTO-12 call header in `header_json`.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// callHeader is the D-PROTO-12 call header as it crosses `header_json`.
type callHeader struct {
	CallID   string `json:"call_id"`
	Key      string `json:"key"`
	Project  string `json:"project,omitempty"`
	Deadline string `json:"deadline"`
	Grace    string `json:"grace"`
}

// callHeaderCtxKey keys the served call's header on the call context.
type callHeaderCtxKey struct{}

// ContextWithCallHeader threads the header_json of the call being served (D-PROTO-12) onto ctx, so
// every request this call relays carries that call's call_id: core derives the caller and its
// permissions from the socket and that call, never from anything the plugin asserts. A plugin
// threads it when it starts serving a row.
func ContextWithCallHeader(ctx context.Context, headerJSON []byte) context.Context {
	return context.WithValue(ctx, callHeaderCtxKey{}, append([]byte(nil), headerJSON...))
}

// CallHeaderFromContext recovers the served call's header, if the serving code threaded one.
func CallHeaderFromContext(ctx context.Context) (callHeader, bool) {
	raw, ok := ctx.Value(callHeaderCtxKey{}).([]byte)
	if !ok || len(raw) == 0 {
		return callHeader{}, false
	}
	var h callHeader
	if err := json.Unmarshal(raw, &h); err != nil {
		return callHeader{}, false
	}
	return h, true
}

// relayHeader builds a relayed request's header: the served call's call_id and budget, naming the
// target key. It never mints a call id — a relay outside a served call is an error, not a new
// identity (D-PROTO-12).
func relayHeader(ctx context.Context, key string) ([]byte, error) {
	h, ok := CallHeaderFromContext(ctx)
	if !ok {
		return nil, errors.New("sdk: relay without the served call's header (D-PROTO-12): thread it with ContextWithCallHeader")
	}
	h.Key = key
	return json.Marshal(h)
}

// rowError converts a reply's `error_json` into a Go error, naming the method and key.
func rowError(method, key string, raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return fmt.Errorf("sdk: %s %s: %s", method, key, string(raw))
	}
	return fmt.Errorf("sdk: %s %s: %s: %s", method, key, e.Code, e.Message)
}

// nodeInputJSON builds the #NodeInput payload for a resolve or validate request: the caller's
// method input as the node body.
func nodeInputJSON(key string, body []byte) ([]byte, error) {
	var v any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, fmt.Errorf("sdk: node input body: %w", err)
		}
	}
	return json.Marshal(map[string]any{"identity": key, "body": v})
}

// Resolve asks core to relay the `resolve` row to key and returns the resolved value as JSON.
func (e *Executor) Resolve(ctx context.Context, key string, body []byte) ([]byte, error) {
	payload, err := nodeInputJSON(key, body)
	if err != nil {
		return nil, err
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Resolve(ctx, &pb.ResolveInput{Resolve: payload, HeaderJson: hdr})
	if err != nil {
		return nil, err
	}
	if err := rowError("resolve", key, out.GetErrorJson()); err != nil {
		return nil, err
	}
	var reply struct {
		Value json.RawMessage `json:"value"`
	}
	if raw := out.GetResolve(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &reply); err != nil {
			return nil, fmt.Errorf("sdk: resolve %s: decode reply: %w", key, err)
		}
	}
	return reply.Value, nil
}

// Validate asks core to relay the `validate` row to key and returns its diagnostics as JSON.
func (e *Executor) Validate(ctx context.Context, key string, body []byte) ([]byte, error) {
	payload, err := nodeInputJSON(key, body)
	if err != nil {
		return nil, err
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Validate(ctx, &pb.ValidateInput{Validate: payload, HeaderJson: hdr})
	if err != nil {
		return nil, err
	}
	if err := rowError("validate", key, out.GetErrorJson()); err != nil {
		return nil, err
	}
	return out.GetValidate(), nil
}

// Call asks core to relay the `call` row to an api key (D-API-1, §5) and returns the api's reply
// as JSON.
func (e *Executor) Call(ctx context.Context, key string, request []byte) ([]byte, error) {
	var v any
	if len(request) > 0 {
		if err := json.Unmarshal(request, &v); err != nil {
			return nil, fmt.Errorf("sdk: call request: %w", err)
		}
	}
	payload, err := json.Marshal(map[string]any{"request": v})
	if err != nil {
		return nil, err
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Call(ctx, &pb.CallInput{Call: payload, HeaderJson: hdr})
	if err != nil {
		return nil, err
	}
	if err := rowError("call", key, out.GetErrorJson()); err != nil {
		return nil, err
	}
	var reply struct {
		Reply json.RawMessage `json:"reply"`
	}
	if raw := out.GetCall(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &reply); err != nil {
			return nil, fmt.Errorf("sdk: call %s: decode reply: %w", key, err)
		}
	}
	return reply.Reply, nil
}

// Migrate asks core to relay the `migrate` row to key and returns the migrated body as JSON.
func (e *Executor) Migrate(ctx context.Context, key, identity string, body []byte) ([]byte, error) {
	var v any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, fmt.Errorf("sdk: migrate body: %w", err)
		}
	}
	payload, err := json.Marshal(map[string]any{"identity": identity, "body": v})
	if err != nil {
		return nil, err
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Migrate(ctx, &pb.MigrateInput{Migrate: payload, HeaderJson: hdr})
	if err != nil {
		return nil, err
	}
	if err := rowError("migrate", key, out.GetErrorJson()); err != nil {
		return nil, err
	}
	var reply struct {
		Body json.RawMessage `json:"body"`
	}
	if raw := out.GetMigrate(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &reply); err != nil {
			return nil, fmt.Errorf("sdk: migrate %s: decode reply: %w", key, err)
		}
	}
	return reply.Body, nil
}

// Project asks core for the `project` host row: the resolved project for an identity (D-PROTO-13).
func (e *Executor) Project(ctx context.Context, identity string) (spec.Resolved, error) {
	payload, err := json.Marshal(map[string]any{"identity": identity})
	if err != nil {
		return spec.Resolved{}, err
	}
	hdr, err := relayHeader(ctx, "host:project")
	if err != nil {
		return spec.Resolved{}, err
	}
	out, err := e.client.Project(ctx, &pb.ProjectInput{Project: payload, HeaderJson: hdr})
	if err != nil {
		return spec.Resolved{}, err
	}
	if err := rowError("project", "host:project", out.GetErrorJson()); err != nil {
		return spec.Resolved{}, err
	}
	var resolved spec.Resolved
	if raw := out.GetProject(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &resolved); err != nil {
			return spec.Resolved{}, fmt.Errorf("sdk: project: decode reply: %w", err)
		}
	}
	return resolved, nil
}
