package sdk

// relay.go — the rows a plugin asks core to relay to another key (D-ROLE-3): one method of the
// method table for one registry key (`<role>:<word>`, D-ROLE-6). Core answers a host row itself and
// relays every other request to the key's owner; a plugin never calls another plugin directly
// (D-PROTO-11). Each request carries the D-PROTO-12 call header in `header_json`.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

// callHeaderCtxKey keys the served call's header on the call context.
type callHeaderCtxKey struct{}

// ContextWithCallHeader threads the header_json of the call being served (D-PROTO-12) onto ctx, so
// every request this call sends carries that call's call_id: core derives the caller and its
// permissions from the socket and that call, never from anything the plugin asserts. A plugin
// threads it when it starts serving a row; both the relay rows and the embedded spec/exec store
// and stream rows read the threaded header.
func ContextWithCallHeader(ctx context.Context, headerJSON []byte) context.Context {
	ctx = context.WithValue(ctx, callHeaderCtxKey{}, append([]byte(nil), headerJSON...))
	var h spec.CallHeader
	if json.Unmarshal(headerJSON, &h) != nil || h.CallID == "" {
		return ctx
	}
	return exec.ContextWithCallHeader(ctx, exec.CallHeader{
		CallID: string(h.CallID), Key: string(h.Key), Project: string(h.Project),
		Deadline: string(h.Deadline), Grace: string(h.Grace),
	})
}

// CallHeaderFromContext recovers the served call's header, if the serving code threaded one.
func CallHeaderFromContext(ctx context.Context) (spec.CallHeader, bool) {
	raw, ok := ctx.Value(callHeaderCtxKey{}).([]byte)
	if !ok || len(raw) == 0 {
		return spec.CallHeader{}, false
	}
	var h spec.CallHeader
	if err := json.Unmarshal(raw, &h); err != nil {
		return spec.CallHeader{}, false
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
	h.Key = spec.Key(key)
	return json.Marshal(h)
}

// rowError is the #Error a call of a row ended with, naming the method and the key, or nil. A plugin that returns it
// through callerror.Answer passes the #Error on as it got it (D-PROTO-7).
func rowError(method, key string, err error) error {
	if err := callerror.Received(err, nil); err != nil {
		return fmt.Errorf("sdk: %s %s: %w", method, key, err)
	}
	return nil
}

// The DESIGN #Ref, #Word and #Digest shapes. The relay validates the identity it sends so a
// registry key or a filesystem path is refused at the source instead of crossing the wire as a
// node identity (D-LAW-5, D-PROTO-6).
var (
	refPattern    = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*(\.[a-z][a-z0-9]*(-[a-z0-9]+)*)*$`)
	wordPattern   = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// validateIdentity refuses anything that is not DESIGN's authored #Ref: a registry key
// (`kind:local`, `kind:migrate`) or a filesystem path (`/tmp/derived-view`) is never a node
// identity.
func validateIdentity(identity spec.Ref) error {
	if !refPattern.MatchString(string(identity)) {
		return fmt.Errorf("sdk: node identity %q is not a #Ref (an authored node identity, never a key or a path)", identity)
	}
	return nil
}

// validateReference validates the linked references of a #NodeInput: a non-nil map keyed by #Ref
// whose values are #Resolved.
func validateReference(identity spec.Ref, reference map[string]spec.Resolved) error {
	if reference == nil {
		return fmt.Errorf("sdk: node %q: the #NodeInput reference map is required", identity)
	}
	for ref, resolved := range reference {
		if !refPattern.MatchString(ref) {
			return fmt.Errorf("sdk: node %q: reference key %q is not a #Ref", identity, ref)
		}
		if !wordPattern.MatchString(string(resolved.Kind)) {
			return fmt.Errorf("sdk: node %q: reference %q: kind %q is not a #Word", identity, ref, resolved.Kind)
		}
		if !digestPattern.MatchString(string(resolved.Digest)) {
			return fmt.Errorf("sdk: node %q: reference %q: digest %q is not a #Digest", identity, ref, resolved.Digest)
		}
		if resolved.Value == nil {
			return fmt.Errorf("sdk: node %q: reference %q: value is required (#Opaque)", identity, ref)
		}
	}
	return nil
}

// opaqueBody marshals body and decodes it into DESIGN's #Opaque (a JSON object). A missing or
// non-object body is refused rather than sent as null.
func opaqueBody(what string, body any) (spec.Opaque, error) {
	if body == nil {
		return nil, fmt.Errorf("sdk: %s: body is required", what)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("sdk: %s: marshal body: %w", what, err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("sdk: %s: body is required", what)
	}
	var opaque spec.Opaque
	if err := json.Unmarshal(raw, &opaque); err != nil {
		return nil, fmt.Errorf("sdk: %s: body must be a JSON object (#Opaque): %w", what, err)
	}
	if opaque == nil {
		return nil, fmt.Errorf("sdk: %s: body is required", what)
	}
	return opaque, nil
}

// NewNodeInput builds DESIGN's #NodeInput for a kind method call from the caller's authored node
// identity (#Ref), its linked references (#Ref -> #Resolved, §11.1 stage 4) and the method body
// (#Opaque). The identity is the caller's authored node identity, never a registry key or a path;
// the reference map is required (pass an empty map when the node links nothing).
func NewNodeInput(identity spec.Ref, reference map[string]spec.Resolved, body any) (spec.NodeInput, error) {
	if err := validateIdentity(identity); err != nil {
		return spec.NodeInput{}, err
	}
	if err := validateReference(identity, reference); err != nil {
		return spec.NodeInput{}, err
	}
	b, err := opaqueBody("node input", body)
	if err != nil {
		return spec.NodeInput{}, err
	}
	return spec.NodeInput{Identity: identity, Body: b, Reference: reference}, nil
}

// MigrateInput is DESIGN's #MigrateInput: the identity of the authored node being migrated and its
// body under the kind's schema.
type MigrateInput struct {
	Identity spec.Ref    `json:"identity"`
	Body     spec.Opaque `json:"body"`
}

// NewMigrateInput builds DESIGN's #MigrateInput from the caller's authored node identity and the
// migration body.
func NewMigrateInput(identity spec.Ref, body any) (MigrateInput, error) {
	if err := validateIdentity(identity); err != nil {
		return MigrateInput{}, err
	}
	b, err := opaqueBody("migrate input", body)
	if err != nil {
		return MigrateInput{}, err
	}
	return MigrateInput{Identity: identity, Body: b}, nil
}

// CallInput is DESIGN's #CallInput: an api method's request payload. The api `call` row is not a
// kind row, so its input carries no node identity.
type CallInput struct {
	Request spec.Opaque `json:"request"`
}

// NewCallInput builds DESIGN's #CallInput from the api request body.
func NewCallInput(request any) (CallInput, error) {
	r, err := opaqueBody("call input", request)
	if err != nil {
		return CallInput{}, err
	}
	return CallInput{Request: r}, nil
}

func validateNodeInput(in spec.NodeInput) error {
	if err := validateIdentity(in.Identity); err != nil {
		return err
	}
	if err := validateReference(in.Identity, in.Reference); err != nil {
		return err
	}
	if in.Body == nil {
		return fmt.Errorf("sdk: node %q: body is required (#Opaque)", in.Identity)
	}
	return nil
}

// Resolve asks core to relay the `resolve` row to key and returns the resolved value as JSON. The
// payload is DESIGN's #NodeInput: the caller's authored node identity, its linked references and
// the method body. key is the call-header target only, never the identity.
func (e *Executor) Resolve(ctx context.Context, key string, in spec.NodeInput) ([]byte, error) {
	if err := validateNodeInput(in); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("sdk: resolve %s: marshal node input: %w", key, err)
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Resolve(ctx, &pb.ResolveInput{Resolve: payload, HeaderJson: hdr})
	if err := rowError("resolve", key, err); err != nil {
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

// Validate asks core to relay the `validate` row to key and returns its diagnostics as JSON. Its
// payload is DESIGN's #NodeInput.
func (e *Executor) Validate(ctx context.Context, key string, in spec.NodeInput) ([]byte, error) {
	if err := validateNodeInput(in); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("sdk: validate %s: marshal node input: %w", key, err)
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Validate(ctx, &pb.ValidateInput{Validate: payload, HeaderJson: hdr})
	if err := rowError("validate", key, err); err != nil {
		return nil, err
	}
	return out.GetValidate(), nil
}

// Check asks core to relay the method table's `check` row to key and returns the verb's
// observation. Its payload is DESIGN's #CheckInput (the resolved check context and venue) and the
// reply is the row's #CheckOutput; the check is still authorized by core from the call header and
// socket, never by the header key alone (D-PROTO-12).
func (e *Executor) Check(ctx context.Context, key string, in spec.CheckInput) (spec.CheckOutput, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return spec.CheckOutput{}, fmt.Errorf("sdk: check %s: marshal input: %w", key, err)
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return spec.CheckOutput{}, err
	}
	out, err := e.client.Check(ctx, &pb.CheckInput{Check: payload, HeaderJson: hdr})
	if err := rowError("check", key, err); err != nil {
		return spec.CheckOutput{}, err
	}
	raw := out.GetCheck()
	if len(raw) == 0 {
		return spec.CheckOutput{}, fmt.Errorf("sdk: check %s: empty #CheckOutput reply (the row must carry an observation)", key)
	}
	var reply spec.CheckOutput
	if err := json.Unmarshal(raw, &reply); err != nil {
		return spec.CheckOutput{}, fmt.Errorf("sdk: check %s: decode reply: %w", key, err)
	}
	return reply, nil
}

// Venue asks core to relay the method table's `venue` row to key and returns the resolved venue
// output (DESIGN #VenueOutput: the venue and its accesses, with the typed display endpoint
// D-VENUE-5 carries). Its payload is DESIGN's #NodeInput and the reply is the row's #VenueOutput;
// the request is authorized by core from the call header and socket, never by the header key
// alone (D-PROTO-12).
func (e *Executor) Venue(ctx context.Context, key string, in spec.NodeInput) (spec.VenueOutput, error) {
	if err := validateNodeInput(in); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("sdk: venue %s: marshal node input: %w", key, err)
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Venue(ctx, &pb.VenueInput{Venue: payload, HeaderJson: hdr})
	if err := rowError("venue", key, err); err != nil {
		return nil, err
	}
	raw := out.GetVenue()
	if len(raw) == 0 {
		return nil, fmt.Errorf("sdk: venue %s: empty #VenueOutput reply (the row must carry the resolved venue)", key)
	}
	var reply spec.VenueOutput
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, fmt.Errorf("sdk: venue %s: decode reply: %w", key, err)
	}
	return reply, nil
}

// Call asks core to relay the `call` row to an api key (D-API-1, §5) and returns the api's reply
// as JSON. Its payload is DESIGN's #CallInput.
func (e *Executor) Call(ctx context.Context, key string, in CallInput) ([]byte, error) {
	if in.Request == nil {
		return nil, fmt.Errorf("sdk: call %s: request is required (#CallInput)", key)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("sdk: call %s: marshal input: %w", key, err)
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Call(ctx, &pb.CallInput{Call: payload, HeaderJson: hdr})
	if err := rowError("call", key, err); err != nil {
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

// Migrate asks core to relay the `migrate` row to key and returns the migrated body as JSON. Its
// payload is DESIGN's #MigrateInput: the caller's authored node identity and the node body.
func (e *Executor) Migrate(ctx context.Context, key string, in MigrateInput) ([]byte, error) {
	if err := validateIdentity(in.Identity); err != nil {
		return nil, err
	}
	if in.Body == nil {
		return nil, fmt.Errorf("sdk: migrate %s: node %q: body is required (#Opaque)", key, in.Identity)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("sdk: migrate %s: marshal input: %w", key, err)
	}
	hdr, err := relayHeader(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := e.client.Migrate(ctx, &pb.MigrateInput{Migrate: payload, HeaderJson: hdr})
	if err := rowError("migrate", key, err); err != nil {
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
	if err := rowError("project", "host:project", err); err != nil {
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

// Closure asks core for the `closure` host row: the plugin closure report of the project the call
// serves (D-PLUG-6, §4.6). The reply carries an initialized plugin list, empty for a project with
// no plugins; a reply with no list is a protocol error, never an empty closure.
func (e *Executor) Closure(ctx context.Context) (spec.ClosureOutput, error) {
	payload, err := json.Marshal(spec.ClosureInput{})
	if err != nil {
		return spec.ClosureOutput{}, err
	}
	hdr, err := relayHeader(ctx, "host:closure")
	if err != nil {
		return spec.ClosureOutput{}, err
	}
	out, err := e.client.Closure(ctx, &pb.ClosureInput{Closure: payload, HeaderJson: hdr})
	if err := rowError("closure", "host:closure", err); err != nil {
		return spec.ClosureOutput{}, err
	}
	var report spec.ClosureOutput
	if raw := out.GetClosure(); len(raw) > 0 {
		if err := json.Unmarshal(raw, &report); err != nil {
			return spec.ClosureOutput{}, fmt.Errorf("sdk: closure: decode reply: %w", err)
		}
	}
	if report.Plugin == nil {
		return spec.ClosureOutput{}, fmt.Errorf("sdk: closure: the reply carries no plugin list; core owes an initialized list (D-PLUG-6)")
	}
	return report, nil
}

// validateKindKey refuses a call-header key that is not the key of the node's kind (`kind:<word>`):
// D-ROLE-7 permits a caller request only under that key, and answers a `driver:` key, a bare word
// or an identity `denied`.
func validateKindKey(method, key string) error {
	if kind, ok := strings.CutPrefix(key, "kind:"); !ok || !wordPattern.MatchString(kind) {
		return fmt.Errorf("sdk: %s %q: the call-header key is the key of the node's kind (`kind:<word>`), never a driver key or an identity (D-ROLE-7)", method, key)
	}
	return nil
}

// callerRequest is a request in which a plugin starts a method on a node (D-ROLE-7), and its call header: key is the
// key of the node's kind. What cannot be one is refused here.
func callerRequest(ctx context.Context, method, key string, identity spec.Ref, in any) (payload, header []byte, err error) {
	if err := validateKindKey(method, key); err != nil {
		return nil, nil, err
	}
	if err := validateIdentity(identity); err != nil {
		return nil, nil, err
	}
	if payload, err = json.Marshal(in); err != nil {
		return nil, nil, fmt.Errorf("sdk: %s %s: marshal request: %w", method, key, err)
	}
	header, err = relayHeader(ctx, key)
	return payload, header, err
}

// Build starts a stage-driven build: it sends core the `build` caller request (D-ROLE-7), the node
// and the form of DESIGN's #BuildRequest, under the one `build` key of the #Request envelope, and
// returns the artifact core's stage sequencer built. It never sends the #BuildInput core derives
// for the kind's owner (`start`, `ir`): no call on this type takes one, so a plain request for
// `build` cannot be sent. key is the call-header target, the key of the node's kind (`kind:pod`),
// never the identity and never a `driver:` key, which core answers `denied`. The sdk checks that the
// key is a kind key, the identity a #Ref and the form a #Word; the closed set of forms is core's to
// answer (`invalid` for a form it does not name), so the sdk carries no second table of them. A
// reply that is not the `build` reply for the form asked for is a protocol error, never an artifact.
func (e *Executor) Build(ctx context.Context, key string, in spec.BuildRequest) (spec.BuildOutput, error) {
	payload, hdr, err := callerRequest(ctx, "build", key, in.Identity, in)
	if err != nil {
		return spec.BuildOutput{}, err
	}
	if !wordPattern.MatchString(in.Form) {
		return spec.BuildOutput{}, fmt.Errorf("sdk: build %s: form %q is not a #Word", key, in.Form)
	}
	out, err := e.client.Build(ctx, &pb.BuildInput{Build: payload, HeaderJson: hdr})
	if err := rowError("build", key, err); err != nil {
		return spec.BuildOutput{}, err
	}
	raw := out.GetBuild()
	if len(raw) == 0 {
		return spec.BuildOutput{}, fmt.Errorf("sdk: build %s: the reply carries no artifact; core owes the built artifact reference (D-ROLE-7)", key)
	}
	var reply spec.BuildOutput
	if err := json.Unmarshal(raw, &reply); err != nil {
		return spec.BuildOutput{}, fmt.Errorf("sdk: build %s: decode reply: %w", key, err)
	}
	if reply.Artifact.Form != in.Form {
		return spec.BuildOutput{}, fmt.Errorf("sdk: build %s: the reply is an artifact of form %q, not the %q asked for", key, reply.Artifact.Form, in.Form)
	}
	if !digestPattern.MatchString(string(reply.Artifact.Digest)) {
		return spec.BuildOutput{}, fmt.Errorf("sdk: build %s: the reply artifact digest %q is not a #Digest", key, reply.Artifact.Digest)
	}
	return reply, nil
}

// Transition starts a transition of a deployment: it sends core the `transition` caller request
// (D-ROLE-7), the node and the target state of DESIGN's #TransitionRequest, under the one
// `transition` key of the #Request envelope, and returns once core's stage sequencer has brought the
// node to that state. The reply is #Done, a result with no body: it must be the `transition` reply,
// an object with no field, never an empty reply and never a body. It never sends the
// #TransitionInput core derives for the driver's owner, and no call on this type takes one, so a
// plain request for `transition` cannot be sent. key is the call-header target, the key of the
// node's kind (`kind:pod`), never the identity and never a `driver:` key, which core answers
// `denied`: a caller never selects the driver. The sdk checks the key, the identity (#Ref) and that
// the state is a #Word; the closed set of target states is core's to answer (`invalid`), so the sdk
// carries no second table of them.
func (e *Executor) Transition(ctx context.Context, key string, in spec.TransitionRequest) error {
	payload, hdr, err := callerRequest(ctx, "transition", key, in.Identity, in)
	if err != nil {
		return err
	}
	if !wordPattern.MatchString(in.To) {
		return fmt.Errorf("sdk: transition %s: target state %q is not a #Word", key, in.To)
	}
	out, err := e.client.Transition(ctx, &pb.TransitionInput{Transition: payload, HeaderJson: hdr})
	if err := rowError("transition", key, err); err != nil {
		return err
	}
	return readDone("transition", key, out.GetTransition())
}

// readDone holds the answer of a method that results in nothing to #Done, an object with no field.
func readDone(method, key string, raw []byte) error {
	if len(raw) == 0 {
		return fmt.Errorf("sdk: %s %s: the reply carries no #Done; core owes the result of the %s (D-ROLE-7)", method, key, method)
	}
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
		return fmt.Errorf("sdk: %s %s: the reply is not a #Done: an object with no field", method, key)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var done spec.Done
	if err := dec.Decode(&done); err != nil {
		return fmt.Errorf("sdk: %s %s: the reply is not a #Done: %w", method, key, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("sdk: %s %s: the reply carries more than one #Done", method, key)
	}
	return nil
}

// Realize asks core to realize a deployment (D-ROLE-7): core gets what the machine grants it, binds and claims it, and
// has the driver of the node bring it to life. key is the key of the node's kind (`kind:pod`): a caller never selects
// the driver. arm gets what the driver sends meanwhile (D-PROTO-10); an error of arm ends the call.
func (e *Executor) Realize(ctx context.Context, key string, in spec.NodeRequest, arm Arm) (spec.RealizeOutput, error) {
	payload, hdr, err := callerRequest(ctx, "realize", key, in.Identity, in)
	if err != nil {
		return spec.RealizeOutput{}, err
	}
	ctx, end := context.WithCancel(ctx)
	defer end()
	stream, err := e.client.Realize(ctx, &pb.RealizeInput{Realize: payload, HeaderJson: hdr})
	if err := rowError("realize", key, err); err != nil {
		return spec.RealizeOutput{}, err
	}
	answer, err := transport.StreamReply(stream, func(raw []byte) error {
		var said spec.StreamWire
		if err := climodel.DecodeReceivedJSON("#Stream", raw, &said); err != nil {
			return fmt.Errorf("what core sends: %w", err)
		}
		return arm(said)
	})
	if err := rowError("realize", key, err); err != nil {
		return spec.RealizeOutput{}, err
	}
	var realized spec.RealizeOutput
	if err := climodel.DecodeReceivedJSON("#RealizeOutput", answer, &realized); err != nil {
		return spec.RealizeOutput{}, fmt.Errorf("sdk: realize %s: the answer of core: %w", key, err)
	}
	return realized, nil
}

// Status asks core for the status of a deployment (D-ROLE-7): core asks the driver of the node, which reports its
// state, and the revision that is active or admitted. key is the key of the node's kind (`kind:pod`): a caller never
// selects the driver. An answer that is no #StatusOutput is an error, never a state.
func (e *Executor) Status(ctx context.Context, key string, in spec.NodeRequest) (spec.StatusOutput, error) {
	payload, hdr, err := callerRequest(ctx, "status", key, in.Identity, in)
	if err != nil {
		return spec.StatusOutput{}, err
	}
	out, err := e.client.Status(ctx, &pb.StatusInput{Status: payload, HeaderJson: hdr})
	if err := rowError("status", key, err); err != nil {
		return spec.StatusOutput{}, err
	}
	var status spec.StatusOutput
	if err := climodel.DecodeReceivedJSON("#StatusOutput", out.GetStatus(), &status); err != nil {
		return spec.StatusOutput{}, fmt.Errorf("sdk: status %s: the answer of core: %w", key, err)
	}
	return status, nil
}

// Lease asks core for the `lease` host row: the lease records core holds, recovered or ended by
// name (D-HW-4, D-HW-13, D-HW-14, §4.6). The request is one key of spec.LeaseInput: `recover`
// runs recovery and answers for every record, `end` is the named end of the one claimant it
// names and answers for that claimant's records. The answer carries the records that remain, the
// holders the call resumed and every holder it reported without touching. A reply with no payload
// is a protocol error, never an empty answer: DESIGN writes the three lists without `!`, so a
// payload of `{}` is the answer of a call with nothing to report.
func (e *Executor) Lease(ctx context.Context, in spec.LeaseInput) (spec.LeaseOutput, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	hdr, err := relayHeader(ctx, "host:lease")
	if err != nil {
		return spec.LeaseOutput{}, err
	}
	out, err := e.client.Lease(ctx, &pb.LeaseInput{Lease: payload, HeaderJson: hdr})
	if err := rowError("lease", "host:lease", err); err != nil {
		return spec.LeaseOutput{}, err
	}
	raw := out.GetLease()
	if len(raw) == 0 {
		return spec.LeaseOutput{}, fmt.Errorf("sdk: lease: the reply carries no answer; core owes one (D-HW-4)")
	}
	var answer spec.LeaseOutput
	if err := json.Unmarshal(raw, &answer); err != nil {
		return spec.LeaseOutput{}, fmt.Errorf("sdk: lease: decode reply: %w", err)
	}
	return answer, nil
}

// Step asks core for the `step` host row: core runs a command's authored steps against a node of
// the call's project and returns one verdict per step (D-PROTO-15). The request carries the node
// and the steps only — core resolves the venue, the phase and every #CheckInput, calls the owners
// and applies the modifiers and matchers once (D-ROLE-5) — and core permits it only on the `run`
// of a subcommand (D-PROTO-12), answering any other call `denied`.
func (e *Executor) Step(ctx context.Context, in spec.StepInput) (spec.StepOutput, error) {
	payload, err := json.Marshal(in)
	if err != nil {
		return spec.StepOutput{}, fmt.Errorf("sdk: step: marshal input: %w", err)
	}
	hdr, err := relayHeader(ctx, "host:step")
	if err != nil {
		return spec.StepOutput{}, err
	}
	out, err := e.client.Step(ctx, &pb.StepInput{Step: payload, HeaderJson: hdr})
	if err := rowError("step", "host:step", err); err != nil {
		return spec.StepOutput{}, err
	}
	raw := out.GetStep()
	if len(raw) == 0 {
		return spec.StepOutput{}, fmt.Errorf("sdk: step: empty #StepOutput reply (the row must carry one verdict per step)")
	}
	var reply spec.StepOutput
	if err := json.Unmarshal(raw, &reply); err != nil {
		return spec.StepOutput{}, fmt.Errorf("sdk: step: decode reply: %w", err)
	}
	return reply, nil
}
