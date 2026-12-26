package sdk

// validate.go — the SchemaValidator (kept in the sdk root — a plugin-side unit not
// relocated by the spec leg) + re-exports of ValidateGenerated / DecodeGeneratedJSON
// (relocated to github.com/opencharly/spec/climodel, #55 import-purity). The CUE
// validation primitives (ValidateCUEValue / ValidateCUEInput) are the R3-shared
// single source in spec/climodel; SchemaValidator.Validate / ValidateJSON delegate
// to them so the sdk root holds NO duplicate validation path.

import (
	"fmt"
	"io/fs"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/schemacompose"
)

// SchemaValidator validates plugin-owned generated values against the CUE source the plugin embeds,
// which is the CUE module its release publishes (D-SCH-8).
type SchemaValidator struct {
	ctx   *cue.Context
	value cue.Value
}

// NewSchemaValidator composes the plugin schema with the module resolution core uses.
func NewSchemaValidator(schemaFS fs.FS, dir string) (*SchemaValidator, error) {
	ctx := cuecontext.New()
	value, err := schemacompose.ServedSchema(ctx, schemaFS, dir)
	if err != nil {
		return nil, fmt.Errorf("compile CUE schema: %w", err)
	}
	return &SchemaValidator{ctx: ctx, value: value}, nil
}

// composedOnce is the schema a server holds its calls to, composed with the first call.
func composedOnce(schemaFS fs.FS, dir string) func() (*SchemaValidator, error) {
	return sync.OnceValues(func() (*SchemaValidator, error) { return NewSchemaValidator(schemaFS, dir) })
}

// defines reports whether the schema has a definition of that name, such as `#VolumeKind`.
func (v *SchemaValidator) defines(definition string) bool {
	return v.value.LookupPath(cue.ParsePath(definition)).Exists()
}

// Validate checks a value against a named definition in the compiled schema.
func (v *SchemaValidator) Validate(definition string, value any) error {
	return climodel.ValidateCUEValue(v.ctx, v.value, definition, value)
}

// ValidateJSON holds received JSON to a named definition of the schema.
func (v *SchemaValidator) ValidateJSON(definition string, payload []byte) error {
	var held any
	return v.receive(definition, payload, &held)
}

// receive is climodel.ReceiveJSON for the schema: it holds one received value to its definition and decodes it.
func (v *SchemaValidator) receive(definition string, payload []byte, into any) error {
	return climodel.ReceiveJSON(v.ctx, v.value, definition, payload, into)
}

// ValidateGenerated validates a generated SDK value against its authoritative
// CUE definition. Command plugins use the same embedded schema as core, so
// moving command ownership never creates a hand-maintained validation copy.
// Relocated to spec/climodel; re-exported here so candy call sites compile UNCHANGED.
var ValidateGenerated = climodel.ValidateGenerated

// DecodeGeneratedJSON strictly decodes one persisted or received JSON value
// into its generated Go type, then validates that typed value against the
// authoritative CUE definition. Typed decoding is required for fields such as
// []byte, whose standard JSON representation is base64 text but whose CUE value
// is bytes. Unknown fields and trailing JSON values are rejected before CUE
// validation so decoding cannot silently discard persisted input. Relocated to
// spec/climodel; re-exported here so candy call sites compile UNCHANGED.
var DecodeGeneratedJSON = climodel.DecodeGeneratedJSON
