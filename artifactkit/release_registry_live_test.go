package artifactkit

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"cuelabs.dev/go/oci/ociregistry/ociauth"
	"cuelabs.dev/go/oci/ociregistry/ociclient"
	"cuelabs.dev/go/oci/ociregistry/ociref"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// TestReadRegistryReleaseLive is a read-only check of a real OCI service and
// an immutable plugin release, deliberately separate from fault injection.
func TestReadRegistryReleaseLive(t *testing.T) {
	refText := os.Getenv("CHARLY_TEST_PLUGIN_OCI_REF")
	pin := digest.Digest(os.Getenv("CHARLY_TEST_PLUGIN_OCI_DIGEST"))
	if refText == "" || pin == "" {
		t.Skip("live OCI registry not configured: set CHARLY_TEST_PLUGIN_OCI_REF and CHARLY_TEST_PLUGIN_OCI_DIGEST")
	}
	ref, err := ociref.Parse(refText)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := ociclient.New(ref.Host, &ociclient.Options{Transport: ociauth.NewStdTransport(ociauth.StdTransportParams{})})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	images, err := storekit.OpenImageStore()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	platform := v1.Platform{OS: runtime.GOOS, Architecture: runtime.GOARCH}
	budget := ReleaseTransferBudget{MaxManifests: 64, MaxBytes: 512 << 20} // explicit live-fixture budget
	got, err := ReadRegistryRelease(ctx, registry, images, ref, pin, platform, budget)
	if err != nil || got == nil || got.Index != pin || len(got.Executable) == 0 {
		t.Fatalf("live registry did not return the exact release: %v", err)
	}
	offline, err := ReadRegistryRelease(ctx, nil, images, ref, pin, platform, budget)
	if err != nil || offline == nil || offline.Index != pin {
		t.Fatalf("could not reopen the pinned release offline: %v", err)
	}
}
