package artifactkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ociref"
	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// ReleaseTransferBudget bounds the registry operations a caller allows for one
// release. MaxBytes counts distinct child manifest and blob bytes, excluding
// the index (bounded by the reader's existing metadata limit).
type ReleaseTransferBudget struct {
	MaxManifests int
	MaxBytes     int64
}

// ReadRegistryRelease fetches the complete OCI graph named by ref through the
// caller's registry connection, verifies the selected platform with ReadRelease, then publishes
// its exact index in images. A pinned, published match can be reopened offline.
// The caller owns registry selection, authentication, the request deadline,
// and the graph budget. Missing data under a published pin is returned as an
// error, not silently replaced.
func ReadRegistryRelease(ctx context.Context, registry ociregistry.Interface, images *storekit.ImageStore, ref ociref.Reference, expected digest.Digest, platform v1.Platform, budget ReleaseTransferBudget) (*Release, error) {
	if budget.MaxManifests < 1 || budget.MaxBytes < 1 {
		return nil, fmt.Errorf("a positive release transfer budget is required")
	}
	if images == nil || ref.Host == "" || ref.Repository == "" || ref.Tag == "" || ref.Digest != "" {
		return nil, fmt.Errorf("a tagged registry release and image store are required")
	}
	key := ref.String()
	if _, err := ociref.Parse(key); err != nil {
		return nil, err
	}
	if expected != "" {
		if err := expected.Validate(); err != nil {
			return nil, err
		}
	}
	st := images.Store()
	if err := st.EnsureLayout(); err != nil {
		return nil, err
	}
	if expected != "" {
		cached, err := readCachedRelease(images, st, key, expected, platform)
		if err != nil || cached != nil {
			return cached, err
		}
	}
	if registry == nil {
		return nil, fmt.Errorf("release %s is not cached and no registry is available", key)
	}
	b, err := registry.GetTag(ctx, ref.Repository, ref.Tag)
	if err != nil {
		return nil, err
	}
	index := b.Descriptor()
	raw, err := checkedRead(b, index, releaseMetadataLimit)
	if err != nil {
		return nil, err
	}
	if index.MediaType != v1.MediaTypeImageIndex || (expected != "" && index.Digest != expected) {
		return nil, fmt.Errorf("image index does not match the declared release")
	}
	// A caller that did not pin the release still has to resolve the current
	// tag. Once the registry's index bytes verify, the exact already-published
	// graph can satisfy that identity without transferring its children again.
	if expected == "" {
		cached, err := readCachedRelease(images, st, key, index.Digest, platform)
		if err != nil || cached != nil {
			return cached, err
		}
	}
	written, err := st.Writing()
	if err != nil {
		return nil, err
	}
	defer func() { _ = written() }()
	pull := releaseGraphReader{registry: registry, repo: ref.Repository, store: st, remaining: budget.MaxBytes, maxManifests: budget.MaxManifests, seen: map[digest.Digest]int64{}}
	if err := pull.read(ctx, raw); err != nil {
		return nil, err
	}
	if _, err := st.PutBlob(raw); err != nil {
		return nil, err
	}
	out, err := ReadRelease(st, index, expected, platform)
	if err != nil {
		return nil, err
	}
	if _, err := images.PublishIndex(ctx, index.Digest.String(), key); err != nil {
		return nil, err
	}
	return out, nil
}

func readCachedRelease(images *storekit.ImageStore, store *storekit.Store, key string, expected digest.Digest, platform v1.Platform) (*Release, error) {
	pin, found, err := images.Lookup(key)
	if err != nil || !found || pin != expected.String() {
		return nil, err
	}
	raw, err := store.ReadBlob(pin)
	if err != nil {
		return nil, err
	}
	index := v1.Descriptor{Digest: expected, Size: int64(len(raw)), MediaType: v1.MediaTypeImageIndex}
	return ReadRelease(store, index, expected, platform)
}

type releaseGraphReader struct {
	registry     ociregistry.Interface
	repo         string
	store        *storekit.Store
	remaining    int64
	maxManifests int
	seen         map[digest.Digest]int64
}

func (r *releaseGraphReader) read(ctx context.Context, raw []byte) error {
	var graph v1.Index
	if err := json.Unmarshal(raw, &graph); err != nil {
		return err
	}
	if len(graph.Manifests) == 0 || len(graph.Manifests) > r.maxManifests {
		return fmt.Errorf("invalid number of release manifests")
	}
	for _, child := range graph.Manifests {
		if child.MediaType != v1.MediaTypeImageManifest {
			return fmt.Errorf("unexpected release child manifest type")
		}
		data, err := r.fetch(ctx, child, true, releaseMetadataLimit)
		if err != nil {
			return err
		}
		var image v1.Manifest
		if err := json.Unmarshal(data, &image); err != nil {
			return err
		}
		if _, err := r.fetch(ctx, image.Config, false, releaseMetadataLimit); err != nil {
			return err
		}
		layerLimit := int64(releaseMetadataLimit)
		if child.Platform != nil && child.ArtifactType == "" {
			layerLimit = releaseExecutableLimit
		}
		for _, layer := range image.Layers {
			if _, err := r.fetch(ctx, layer, false, layerLimit); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *releaseGraphReader) fetch(ctx context.Context, d v1.Descriptor, manifest bool, maxBytes int64) ([]byte, error) {
	if err := d.Digest.Validate(); err != nil {
		return nil, err
	}
	if d.Size < 1 || d.Size > maxBytes {
		return nil, fmt.Errorf("invalid release descriptor size")
	}
	if size, ok := r.seen[d.Digest]; ok {
		if size != d.Size {
			return nil, fmt.Errorf("conflicting sizes for one release descriptor")
		}
		return r.store.ReadBlob(d.Digest.String())
	}
	if d.Size > r.remaining {
		return nil, fmt.Errorf("release content exceeds fetch bound")
	}
	var body ociregistry.BlobReader
	var err error
	if manifest {
		body, err = r.registry.GetManifest(ctx, r.repo, d.Digest)
	} else {
		body, err = r.registry.GetBlob(ctx, r.repo, d.Digest)
	}
	if err != nil {
		return nil, err
	}
	data, err := checkedRead(body, d, maxBytes)
	if err != nil {
		return nil, err
	}
	if _, err := r.store.PutBlob(data); err != nil {
		return nil, err
	}
	r.seen[d.Digest] = d.Size
	r.remaining -= d.Size
	return data, nil
}

func checkedRead(r io.ReadCloser, d v1.Descriptor, max int64) ([]byte, error) {
	defer func() { _ = r.Close() }()
	if err := d.Digest.Validate(); err != nil {
		return nil, err
	}
	if d.Size < 1 || d.Size > max {
		return nil, fmt.Errorf("invalid release descriptor size")
	}
	b, err := io.ReadAll(io.LimitReader(r, d.Size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) != d.Size || digest.FromBytes(b) != d.Digest {
		return nil, fmt.Errorf("release descriptor size or digest does not match")
	}
	return b, nil
}
