package sdk

// verb.go carries the shared helpers every OUT-OF-PROCESS check-verb provider uses: the
// {status,message} reply builder (ResultJSON, relocated to spec/ops) and the
// required-modifier check (kept here — a verb-specific reflection helper). The
// boilerplate the EXEC-based verb plugins (dbus/record/wl) formerly each carried,
// hoisted so the transport-invisible verb-serving surface has ONE home (R3).

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/opencharly/spec/ops"
	"github.com/opencharly/spec/spec"
)

// ResultJSON builds the InvokeReply an out-of-process check verb's Invoke returns — the SAME
// {status,message} shape every verb plugin (and ServeCheckVerb) emits (R3). Relocated to
// spec/ops; re-exported here so candy call sites compile UNCHANGED.
var ResultJSON = ops.ResultJSON

// OpModifierZero reports whether the modifier named `name` is absent (zero) on the step. A
// verb's fields live in its input map; an unknown name is absent.
func OpModifierZero(op *spec.Step, name string) bool {
	if op == nil {
		return true
	}
	fields, _ := op.Input.(map[string]any)
	rv := reflect.ValueOf(fields[name])
	return !rv.IsValid() || rv.IsZero()
}

// RequireModifiers verifies every modifier a method requires is present on op, using the
// generic OpModifierZero — so a plugin keeps ONLY its requiredModifiers map (genuinely per-verb
// data) and drops both its copy-pasted modifierZero func and the CheckRequiredModifiers wrapper
// call (R3). It is CheckRequiredModifiers bound to OpModifierZero.
func RequireModifiers(method string, op *spec.Step, required map[string][]string) error {
	return CheckRequiredModifiers(method, op, required, OpModifierZero)
}

// CheckRequiredModifiers verifies every modifier a method requires is present on op, returning
// a "missing required modifier(s): …" error naming the absent ones. required maps a method
// name to its required modifier field names, and isZero reports whether a named modifier is
// absent (zero) on op. RequireModifiers binds isZero to the generic OpModifierZero; this lower
// form stays for a verb whose zero-semantics genuinely differ from plain reflection (R3).
func CheckRequiredModifiers(method string, op *spec.Step, required map[string][]string, isZero func(op *spec.Step, name string) bool) error {
	var missing []string
	for _, f := range required[method] {
		if isZero(op, f) {
			missing = append(missing, f)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("missing required modifier(s): %s", strings.Join(missing, ", "))
}
