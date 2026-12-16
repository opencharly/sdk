package sdk

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestSchemaValidatorComposesImportedSchema(t *testing.T) {
	const src = `import "github.com/opencharly/spec/schema"
 #OciProbeAlt: {
    merge: {request!: {merge!: schema.#MergeRequest}}
    inspect_user: {request!: {inspect_user!: schema.#ImageUserInput}}
    cache_push: {request!: {cache_push!: schema.#CacheTransferRequest}}
    cache_pull: {request!: {cache_pull!: schema.#CacheTransferRequest}}
    plugin_push: {request!: {plugin_push!: schema.#PluginArtifactTransferRequest}}
    plugin_pull: {request!: {plugin_pull!: schema.#PluginArtifactTransferRequest}}
 }
 #OciProbe: or([for _, a in #OciProbeAlt {a}])
 `
	fs := fstest.MapFS{"schema/oci.cue": {Data: []byte(src)}}
	caps, err := BuildCapabilities("fixture", []ProvidedCapability{{Class: "api", Word: "oci", InputDef: "#OciProbe"}}, fs, "schema")
	if err != nil {
		t.Fatal(err)
	}
	if len(caps.GetProvided()) != 1 || !strings.Contains(caps.GetSchemaCue(), `import "github.com/opencharly/spec/schema"`) {
		t.Fatalf("missing one capability or import")
	}
	v, err := NewSchemaValidator(fs, "schema")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, raw string
		ok        bool
	}{
		{"typed-inspect", `{"request":{"inspect_user":{"ref":"example.invalid/fixture:latest","uid":1000}}}`, true},
		{"typed-merge", `{"request":{"merge":{"image_ref":"example.invalid/fixture:latest","max_mb":128,"max_total_mb":256,"engine":"fixture","dry_run":true}}}`, true},
		{"typed-cache-pull", `{"request":{"cache_pull":{"dir":"/fixture/layout","ref":"example.invalid/fixture:latest"}}}`, true},
		{"typed-plugin-push", `{"request":{"plugin_push":{"dir":"/fixture/layout","ref":"example.invalid/fixture:latest","platform":"linux/amd64"}}}`, true},
		{"two-ops", `{"request":{"inspect_user":{"ref":"fixture","uid":1000},"cache_pull":{"dir":"/fixture/layout","ref":"fixture"}}}`, false},
		{"legacy-env", `{"oci_op":"inspect-user","params":{"ref":"fixture","uid":1000}}`, false},
		{"bad-uid", `{"request":{"inspect_user":{"ref":"fixture","uid":"1000"}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := v.ValidateJSON("#OciProbe", []byte(tc.raw))
			if (err == nil) != tc.ok {
				t.Fatalf("expected valid=%v: %v", tc.ok, err)
			}
		})
	}
}
