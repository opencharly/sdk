package deploykit

// image_store_live_test.go — the R8 live arms for W3.7.
//
// Each arm runs against a REAL engine or skips VISIBLY, naming the mechanism that
// is missing. No engine is mocked: a store that cannot be reached is a skip, not
// a fake success.
//
// The annotation control is measured at the engine boundary, exactly as the W3.7
// spike measured it: the SAME image is exported twice — once annotated with
// `io.containerd.image.name=<full-ref>` plus a tag-only
// `org.opencontainers.image.ref.name`, and once with the tag-only annotation
// alone (the archive a `--output type=oci` build produces WITHOUT `name=`). The
// first is addressable by its full reference on every engine; the second is not,
// which is what proves the annotation — not coincidence — does the naming.

import (
	"errors"
	"strings"
	"testing"
)

// isUnsupportedOCILayout reports the engine's own refusal to read an OCI image
// layout. Docker's classic importer falls back to its legacy tar shape and looks
// for a `json` blob an OCI archive does not carry — the measured CI signature is
// `open .../blobs/json: no such file or directory`. The W3.7 contract is measured
// on the OCI layout, so an engine below that support is a VISIBLE SKIP. The
// signature is deliberately narrow: any other load failure stays a failure.
func isUnsupportedOCILayout(err error) bool {
	return err != nil && strings.Contains(err.Error(), "blobs/json")
}

// TestIsUnsupportedOCILayout pins the narrow skip signature: the measured
// Docker-classic importer message is a capability skip; every other load error
// stays a failure.
func TestIsUnsupportedOCILayout(t *testing.T) {
	cases := []struct {
		message string
		want    bool
	}{
		{"docker load: exit 1: open /var/lib/docker/tmp/docker-import-1/blobs/json: no such file or directory", true},
		{"docker load: exit 1: Cannot connect to the Docker daemon at unix:///var/run/docker.sock", false},
		{"docker load: exit 1: permission denied", false},
	}
	for _, tc := range cases {
		if got := isUnsupportedOCILayout(errors.New(tc.message)); got != tc.want {
			t.Fatalf("isUnsupportedOCILayout(%q) = %v, want %v", tc.message, got, tc.want)
		}
	}
	if isUnsupportedOCILayout(nil) {
		t.Fatal("isUnsupportedOCILayout(nil) = true")
	}
}
