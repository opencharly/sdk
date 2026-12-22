package buildkit

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestOwnCandyTakesEveryContentField reads the content fields from the contract's own type, so a
// field a box may write and OwnCandy leaves out fails here (DESIGN D-CANDY-2).
func TestOwnCandyTakesEveryContentField(t *testing.T) {
	content := reflect.VisibleFields(reflect.TypeFor[spec.Content]())
	fields := append(make([]string, 0, len(content)+4), "OSOverride", "Need", "Use", "Provide")
	for _, f := range content {
		fields = append(fields, f.Name)
	}
	for _, field := range fields {
		var img spec.BoxConfig
		in := reflect.ValueOf(&img).Elem().FieldByName(field)
		if !in.IsValid() {
			t.Errorf("a box has no field %s", field)
			continue
		}
		in.Set(oneOf(t, in.Type()))
		_, own, ok := OwnCandy("web", img)
		if !ok {
			t.Errorf("OwnCandy leaves out %s", field)
			continue
		}
		if out := reflect.ValueOf(own).Elem().FieldByName(field); !reflect.DeepEqual(out.Interface(), in.Interface()) {
			t.Errorf("OwnCandy gives %s as %v, want %v", field, out, in)
		}
	}
}

// oneOf is a value of a list, a map or a pointer type that is not empty.
func oneOf(t *testing.T, typ reflect.Type) reflect.Value {
	t.Helper()
	if typ == reflect.TypeFor[[]spec.PackageEntry]() {
		var entry spec.PackageEntry // an entry without a name does not marshal
		if err := json.Unmarshal([]byte(`"jq"`), &entry); err != nil {
			t.Fatal(err)
		}
		return reflect.ValueOf([]spec.PackageEntry{entry})
	}
	switch typ.Kind() {
	case reflect.Slice:
		return reflect.MakeSlice(typ, 1, 1)
	case reflect.Map:
		m := reflect.MakeMap(typ)
		m.SetMapIndex(reflect.ValueOf("a").Convert(typ.Key()), reflect.Zero(typ.Elem()))
		return m
	case reflect.Pointer:
		return reflect.New(typ.Elem())
	}
	t.Fatalf("no value for the type %s", typ)
	return reflect.Value{}
}
