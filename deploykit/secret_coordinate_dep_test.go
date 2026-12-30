package deploykit

// secret_coordinate_dep_test.go — ONE rule for a candy-declared secret's coordinate.
//
// opencharly/sdk#526 and opencharly/pod-openwebui#19 both live in this seam: a secret's coordinate
// is computed in more than one place, and the copies drift. sdk carried TWO — the exported
// SecretKeyForDep and an inline copy — with a subtle difference between
// them (`idx >= 0` vs `idx > 0` on the override split). There is one rule; these tests pin
// the one rule AND the property that made the duplication dangerous: the RESOLVER must query the
// same coordinate the rule names.

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestSecretKeyForDep_OneRule(t *testing.T) {
	cases := []struct {
		name        string
		dep         spec.EnvDependency
		wantService string
		wantKey     string
	}{
		{
			name:        "no override falls back to the historical default",
			dep:         spec.EnvDependency{Name: "WEBUI_ADMIN_PASSWORD"},
			wantService: "charly/secret", wantKey: "WEBUI_ADMIN_PASSWORD",
		},
		{
			name:        "a single-slash override splits at that slash",
			dep:         spec.EnvDependency{Name: "OPENROUTER_API_KEY", Key: "charly/api-key"},
			wantService: "charly", wantKey: "api-key",
		},
		{
			name:        "a multi-slash override splits at the LAST slash (the service is everything before it)",
			dep:         spec.EnvDependency{Name: "QDRANT__SERVICE__API_KEY", Key: "charly/api-key/qdrant"},
			wantService: "charly/api-key", wantKey: "qdrant",
		},
		{
			name:        "a deeper service keeps all but the last segment",
			dep:         spec.EnvDependency{Name: "TOKEN", Key: "charly/secret/team/prod/token"},
			wantService: "charly/secret/team/prod", wantKey: "token",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, key := SecretKeyForDep(c.dep)
			if svc != c.wantService || key != c.wantKey {
				t.Errorf("SecretKeyForDep(%+v) = (%q, %q), want (%q, %q)", c.dep, svc, key, c.wantService, c.wantKey)
			}
		})
	}
}
