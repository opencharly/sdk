package deploykit

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/opencharly/spec/container"
)

// TestAmbiguousShortNameIsTheSkipDecision drives the REAL resolver to its ambiguity error — two
// untagged images of the same name in two repositories, the one shape electResolvedImage refuses —
// and proves the live arm's decision recognises exactly that error. It is the regression arm the
// fix needs: on the tree before the fix the package does not build (ambiguousShortName is absent),
// so this test fails there and passes here.
func TestAmbiguousShortNameIsTheSkipDecision(t *testing.T) {
	origList := container.ListLocalImages
	origExists := container.LocalImageExists
	t.Cleanup(func() {
		container.ListLocalImages = origList
		container.LocalImageExists = origExists
	})
	container.LocalImageExists = func(engine, ref string) bool { return true }
	container.ListLocalImages = func(engine string) ([]container.LocalImageInfo, error) {
		return []container.LocalImageInfo{
			{Names: []string{"ghcr.io/opencharly/arch:latest"}},
			{Names: []string{"localhost/other/arch:latest"}},
		}, nil
	}

	_, err := ResolveBoxRef(context.Background(), nil, "arch")
	if err == nil {
		t.Fatal("two untagged images of one short name in two repositories must not resolve")
	}
	if !strings.Contains(err.Error(), "ambiguous short name") {
		t.Fatalf("the resolver did not take its ambiguity path: %v", err)
	}
	if !ambiguousShortName(err) {
		t.Fatalf("the real ambiguity error is not recognised as the skip decision: %v", err)
	}
	for _, other := range []error{
		nil,
		context.Canceled,
		errors.New(`resolving bootc image "arch": image not found in local storage`),
		errors.New("ambiguous vm deploy lookup for \"x\""),
	} {
		if ambiguousShortName(other) {
			t.Fatalf("%v must not be read as an ambiguous short name", other)
		}
	}
}
