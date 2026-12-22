package sdk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// KindRules answers a message for each rule of its kind that the node breaks, of the rules a schema
// cannot express (D-ROLE-8). Its error means that the node could not be judged, and ends the call.
type KindRules func(context.Context, spec.ValidateInput) ([]string, error)

// KindRow serves the methods of a plugin's kinds that need no code of the plugin (D-ROLE-1): `resolve`
// answers a node's body, linked and with its defaults, as its value, and `validate` runs the kind's rules.
// A kind plugin embeds it beside *Meta in its CharlyServer.
type KindRow struct {
	rules  map[string]KindRules
	schema func() (*SchemaValidator, error)
}

// NewKindRow serves each word of rules. A word without rules has no `validate`: core holds its body to
// the schema already. dir is where schema, the CUE module the plugin embeds, has its package.
func NewKindRow(schema fs.FS, dir string, rules map[string]KindRules) *KindRow {
	// Calls that run at once share the composed schema: a CUE value never changes.
	return &KindRow{rules, sync.OnceValues(func() (*SchemaValidator, error) { return NewSchemaValidator(schema, dir) })}
}

// NewKindServer is the whole CharlyServer of a plugin that serves only kinds: the module and the methods
// of its reply to `describe`, and the KindRow of its schema and rules.
func NewKindServer(module spec.Module, schema fs.FS, dir string, rules map[string]KindRules) pb.CharlyServer {
	row := NewKindRow(schema, dir, rules)
	d := spec.DescribeOutput{Module: module}
	d.Method.Kind = row.Method()
	return struct {
		*Meta
		*KindRow
	}{NewMeta(d), row}
}

// Method names the methods of each kind, for the plugin's reply to `describe` (D-PROTO-5).
func (r *KindRow) Method() map[string][]spec.Word {
	method := map[string][]spec.Word{}
	for word, rules := range r.rules {
		method[word] = []spec.Word{"resolve"}
		if rules != nil {
			method[word] = append(method[word], "validate")
		}
	}
	return method
}

// Resolve answers the node's body as its value, and the digest of that value.
func (r *KindRow) Resolve(_ context.Context, in *pb.ResolveInput) (*pb.ResolveOutput, error) {
	var node spec.NodeInput
	call, _, err := r.receive(in.GetHeaderJson(), "#NodeInput", in.GetResolve(), &node, &node.Body)
	if err != nil {
		return nil, ofNode(err, node.Identity)
	}
	value, err := json.Marshal(node.Body)
	if err != nil {
		return nil, ofNode(callerror.Errorf("internal", "%s", err), node.Identity)
	}
	digest, err := storekit.DigestOf(value)
	if err != nil {
		return nil, ofNode(callerror.Errorf("internal", "%s", err), node.Identity)
	}
	out, err := json.Marshal(spec.ResolveOutput{Value: node.Body, Digest: spec.Digest(digest)})
	if err != nil {
		return nil, ofNode(callerror.Errorf("internal", "%s", err), node.Identity)
	}
	return &pb.ResolveOutput{Resolve: out, CallId: call}, nil
}

// Validate answers a diagnostic for each rule the node breaks.
func (r *KindRow) Validate(ctx context.Context, in *pb.ValidateInput) (*pb.ValidateOutput, error) {
	var node spec.ValidateInput
	call, word, err := r.receive(in.GetHeaderJson(), "#ValidateInput", in.GetValidate(), &node, &node.Body)
	if err == nil && r.rules[word] == nil {
		err = fmt.Errorf("the kind %s has no validate", word)
	}
	if err != nil {
		return nil, ofNode(err, node.Identity)
	}
	broken, err := r.rules[word](ctx, node)
	if err != nil {
		return nil, ofNode(err, node.Identity)
	}
	answer := spec.ValidateOutput{Diagnostic: []spec.Diagnostic{}}
	for _, message := range broken {
		answer.Diagnostic = append(answer.Diagnostic, spec.Diagnostic{Severity: spec.SeverityError, Path: string(node.Identity), Message: message})
	}
	out, err := json.Marshal(answer)
	if err != nil {
		return nil, ofNode(callerror.Errorf("internal", "%s", err), node.Identity)
	}
	return &pb.ValidateOutput{Validate: out, CallId: call}, nil
}

// receive reads one call: its header, its input under the contract's definition, and the node's body
// under the definition of the kind the header names (D-PROTO-6). A field of the input it does not know
// is one a later contract added (D-PLUG-9). It answers the call's id and the kind's word.
func (r *KindRow) receive(headerJSON []byte, definition string, payload []byte, node any, body *spec.Opaque) (call, word string, err error) {
	var header spec.CallHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return "", "", fmt.Errorf("#CallHeader: %w", err)
	}
	call = string(header.CallID)
	in := json.NewDecoder(bytes.NewReader(payload))
	in.UseNumber() // a whole number stays one
	if err := in.Decode(node); err != nil {
		return call, "", fmt.Errorf("%s: %w", definition, err)
	}
	word, ok := strings.CutPrefix(string(header.Key), "kind:")
	if _, served := r.rules[word]; !ok || !served {
		return call, "", fmt.Errorf("the key %q is not a kind this plugin serves", header.Key)
	}
	if err := ValidateGenerated(definition, node); err != nil {
		return call, word, err
	}
	schema, err := r.schema()
	if err != nil {
		return call, word, callerror.Errorf("internal", "%s", err)
	}
	written, err := json.Marshal(*body)
	if err != nil {
		return call, word, err
	}
	return call, word, schema.ValidateJSON(bodyDefinition(word), written)
}

// bodyDefinition is the name of a kind's body in its plugin's schema: `#LocalSetup` for `local_setup`
// (D-SCH-10). A plugin serves its words without their namespace (D-PLUG-7).
func bodyDefinition(word string) string {
	name := "#"
	for part := range strings.FieldsFuncSeq(word, func(r rune) bool { return r == '_' }) {
		name += strings.ToUpper(part[:1]) + part[1:]
	}
	return name
}

// ofNode is the error a call for this node ends with (D-PROTO-7): `invalid`, unless err has a code. An
// error with an identity that is none could not be read, so it leaves that out.
func ofNode(err error, identity spec.Ref) error {
	if ValidateGenerated("#Ref", identity) != nil {
		identity = ""
	}
	var failed *callerror.Error
	if !errors.As(err, &failed) {
		return &callerror.Error{Said: spec.Error{Code: "invalid", Message: spec.Text(err.Error()), Identity: identity}}
	}
	said := failed.Said
	said.Identity = cmp.Or(said.Identity, identity)
	return &callerror.Error{Said: said}
}
