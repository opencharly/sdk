package kit

import "testing"

func TestBareVolumeName(t *testing.T) {
	for _, c := range []struct{ name, box, instance, want string }{
		{"charly-app-data", "app", "", "data"},
		{"charly-app-one-data", "app", "one", "data"},
		{"charly-shared-app-models", "app", "", "models"},
		{"charly-other-data", "app", "", "charly-other-data"},
	} {
		if got := BareVolumeName(c.name, c.box, c.instance); got != c.want {
			t.Errorf("BareVolumeName(%q, %q, %q) = %q, want %q", c.name, c.box, c.instance, got, c.want)
		}
	}
}
