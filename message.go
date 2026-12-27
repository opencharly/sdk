package sdk

import (
	"fmt"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	cuejson "cuelang.org/go/encoding/json"

	"github.com/opencharly/spec/schema"
	"github.com/opencharly/spec/schemaconcat"
)

// contract is spec's schema. A cue.Context serves one caller at a time.
var contract struct {
	sync.Mutex
	ctx  *cue.Context
	root cue.Value
	err  error
	once sync.Once
}

// readMessage reads one message of the protocol into its Go type (D-PROTO-6). The JSON itself is held to the
// closed definition, so a field the definition does not have is an error, and a field left out has its default.
// Decoding into Go first would drop the one and leave the other empty. An error names the definition and the
// field and quotes what is wrong, but for a message with the value of a secret, which no output may have (D-SEC-1).
func readMessage(definition string, raw []byte, into any) (err error) {
	if definition == "#SecretWrite" || definition == "#SecretValue" {
		defer func() {
			if err != nil {
				err = fmt.Errorf("the message is no %s", definition)
			}
		}()
	}
	contract.Lock()
	defer contract.Unlock()
	contract.once.Do(func() {
		source, _, err := schemaconcat.ConcatSchema(schema.FS, ".", nil)
		if err != nil {
			contract.err = err
			return
		}
		contract.ctx = cuecontext.New()
		contract.root = contract.ctx.CompileString(source)
		contract.err = contract.root.Err()
	})
	if contract.err != nil {
		return fmt.Errorf("read the contract: %w", contract.err)
	}
	expr, err := cuejson.Extract(definition, raw)
	if err != nil {
		return fmt.Errorf("%s: %w", definition, err)
	}
	message := contract.root.LookupPath(cue.ParsePath(definition)).Unify(contract.ctx.BuildExpr(expr))
	if err := message.Validate(cue.Concrete(true)); err != nil {
		return err
	}
	return message.Decode(into)
}
