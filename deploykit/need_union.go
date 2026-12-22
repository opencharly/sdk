package deploykit

import (
	"maps"
	"reflect"

	"github.com/opencharly/spec/spec"
)

// unionNeed is the union of two declared needs (D-CAP-6), entry by entry within each capability
// type. Of an entry both name it keeps a's, the box's before a candy's: the grant resolves a
// conflict. A type written without an entry stays, because `gpu: {}` asks for any vendor (D-HW-9).
// A type whose value is no map holds no entry; the load refuses it before a union reads it.
// Neither argument is written to; the result is nil when both are empty.
func unionNeed(a, b spec.Need) spec.Need {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make(spec.Need, len(a)+len(b))
	for _, need := range []spec.Need{b, a} {
		for word, written := range need {
			entries, isMap := openMap(written)
			if !isMap {
				continue
			}
			if have, merges := out[word].(map[string]any); merges {
				maps.Copy(have, entries)
				continue
			}
			out[word] = entries
		}
	}
	return out
}

// openMap copies an open value that is a map. A map inside an open value has the type its decoder
// gives it: YAML repeats the type of the value around it, JSON writes a plain map.
func openMap(value any) (map[string]any, bool) {
	plain := reflect.TypeFor[map[string]any]()
	v := reflect.ValueOf(value)
	if !v.IsValid() || !v.CanConvert(plain) {
		return nil, false
	}
	out := map[string]any{}
	maps.Copy(out, v.Convert(plain).Interface().(map[string]any))
	return out, true
}
