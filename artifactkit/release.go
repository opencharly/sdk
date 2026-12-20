// Package artifactkit reads plugin releases through their standard OCI image
// index. All content is verified in StoreKit before it is returned.
package artifactkit

import (
	"fmt"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go/v1"
)

// Release holds the verified bytes referenced by one immutable OCI index.
// Reading does not execute the plugin or write an executable view.
type Release struct {
	Index      digest.Digest
	Executable []byte
	Candy      []byte
	Schema     []byte
	Document   []byte
}

// ReadRelease reads a stored OCI index. When the declaration pins a digest,
// pass it as expected to ensure the selected release is the same index.
func ReadRelease(store *storekit.Store, index v1.Descriptor, expected digest.Digest, platform v1.Platform) (*Release, error) {
	selection, err := selectReleaseIndex(store, index, expected, platform)
	if err != nil {
		return nil, err
	}
	document, err := releaseDocument(store, selection.Document)
	if err != nil {
		return nil, err
	}
	candy, err := releaseDataPayload(store, selection.Candy, candyType)
	if err != nil {
		return nil, fmt.Errorf("read plugin candy: %w", err)
	}
	if err := readYAMLMapping(candy); err != nil {
		return nil, fmt.Errorf("decode plugin candy: %w", err)
	}
	schema, err := releaseDataPayload(store, selection.Schema, cueType)
	if err != nil {
		return nil, fmt.Errorf("read plugin schema: %w", err)
	}
	if err := readSchemaArchive(schema); err != nil {
		return nil, err
	}
	executable, err := releaseExecutable(store, selection.Image, platform)
	if err != nil {
		return nil, err
	}
	return &Release{Index: selection.Index, Executable: executable, Candy: candy, Schema: schema, Document: document}, nil
}
