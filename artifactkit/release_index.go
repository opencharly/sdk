package artifactkit

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	candyType    = "application/vnd.opencharly.plugin.candy.v1+yaml"
	cueType      = "application/vnd.opencharly.plugin.cue.v1.tar"
	documentType = "application/vnd.opencharly.plugin.document.v1"
)

type selectedRelease struct {
	Index    digest.Digest
	Image    v1.Descriptor
	Candy    v1.Descriptor
	Schema   v1.Descriptor
	Document v1.Descriptor
}

func selectReleaseIndex(store *storekit.Store, index v1.Descriptor, expected digest.Digest, platform v1.Platform) (selectedRelease, error) {
	var out selectedRelease
	if index.Size > releaseMetadataLimit {
		return out, fmt.Errorf("plugin release index is too large")
	}
	if index.MediaType != v1.MediaTypeImageIndex {
		return out, fmt.Errorf("plugin release must be an OCI image index")
	}
	if expected != "" && index.Digest != expected {
		return out, fmt.Errorf("plugin release digest %s does not match %s", index.Digest, expected)
	}
	b, err := readReleaseBlob(store, index)
	if err != nil {
		return out, err
	}
	var idx v1.Index
	if err := json.Unmarshal(b, &idx); err != nil {
		return out, fmt.Errorf("decode plugin release index: %w", err)
	}
	if idx.SchemaVersion != 2 || idx.MediaType != v1.MediaTypeImageIndex {
		return out, fmt.Errorf("invalid OCI release index")
	}
	out.Index = index.Digest
	for _, d := range idx.Manifests {
		var slot *v1.Descriptor
		role := d.ArtifactType
		if d.Platform != nil && d.ArtifactType == "" && d.Platform.OS == platform.OS &&
			d.Platform.Architecture == platform.Architecture && d.Platform.Variant == platform.Variant {
			slot = &out.Image
			role = platform.OS + "/" + platform.Architecture + "/" + platform.Variant
		} else {
			switch d.ArtifactType {
			case candyType:
				slot = &out.Candy
			case cueType:
				slot = &out.Schema
			case documentType:
				slot = &out.Document
			}
		}
		if slot == nil {
			continue
		}
		if slot.Digest != "" {
			return selectedRelease{}, fmt.Errorf("duplicate release descriptor for %s", role)
		}
		if d.MediaType != v1.MediaTypeImageManifest || d.Size <= 0 || d.Digest.Validate() != nil {
			return selectedRelease{}, fmt.Errorf("invalid release descriptor for %s", role)
		}
		*slot = d
	}
	if out.Image.Digest == "" {
		return selectedRelease{}, fmt.Errorf("plugin release has no image for %s", strings.TrimSuffix(platform.OS+"/"+platform.Architecture+"/"+platform.Variant, "/"))
	}
	for _, v := range []struct {
		name string
		d    v1.Descriptor
	}{{"candy", out.Candy}, {"CUE module", out.Schema}, {"repository document", out.Document}} {
		if v.d.Digest == "" {
			return selectedRelease{}, fmt.Errorf("plugin release has no %s", v.name)
		}
	}
	return out, nil
}

func readReleaseBlob(store *storekit.Store, d v1.Descriptor) ([]byte, error) {
	if d.Size <= 0 || d.Digest.Validate() != nil {
		return nil, fmt.Errorf("invalid OCI descriptor %s", d.Digest)
	}
	b, err := store.ReadBlob(d.Digest.String())
	if err != nil {
		return nil, err
	}
	if int64(len(b)) != d.Size {
		return nil, fmt.Errorf("blob %s does not match its OCI descriptor", d.Digest)
	}
	return b, nil
}
