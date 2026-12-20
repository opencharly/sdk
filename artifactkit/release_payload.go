package artifactkit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencontainers/image-spec/specs-go/v1"
	"go.yaml.in/yaml/v4"
)

const releaseMetadataLimit = 4 << 20

func releaseManifest(store *storekit.Store, d v1.Descriptor, artifact string) (v1.Manifest, error) {
	var m v1.Manifest
	if d.MediaType != v1.MediaTypeImageManifest || d.ArtifactType != artifact || d.Size > releaseMetadataLimit {
		return m, fmt.Errorf("invalid release manifest descriptor (%s)", artifact)
	}
	raw, err := readReleaseBlob(store, d)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("decode release manifest: %w", err)
	}
	if m.SchemaVersion != 2 || m.MediaType != v1.MediaTypeImageManifest || m.ArtifactType != artifact || m.Config.Size > releaseMetadataLimit {
		return m, fmt.Errorf("invalid release manifest (%s)", artifact)
	}
	return m, nil
}

func releaseDataPayload(store *storekit.Store, d v1.Descriptor, artifact string) ([]byte, error) {
	m, err := releaseManifest(store, d, artifact)
	if err != nil {
		return nil, err
	}
	if len(m.Layers) != 1 || m.Layers[0].Size > releaseMetadataLimit {
		return nil, fmt.Errorf("invalid release metadata layer (%s)", artifact)
	}
	if _, err := readReleaseBlob(store, m.Config); err != nil {
		return nil, fmt.Errorf("verify release metadata config: %w", err)
	}
	return readReleaseBlob(store, m.Layers[0])
}

// A correctly addressed arbitrary text file cannot stand in for charly.yml.
func releaseDocument(store *storekit.Store, selected selectedRelease) ([]byte, error) {
	if selected.Index == "" {
		return nil, fmt.Errorf("release document has no selected index")
	}
	raw, err := releaseDataPayload(store, selected.Document, documentType)
	if err != nil {
		return nil, err
	}
	var document map[string]yaml.Node
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("decode repository document: %w", err)
	}
	if len(document) == 0 {
		return nil, fmt.Errorf("repository document has no mapping entries")
	}
	return raw, nil
}

// releaseExecutable reads the binary from the one selected platform image.
// It never extracts a filesystem tree or runs an entry point.
func releaseExecutable(store *storekit.Store, selected selectedRelease) ([]byte, error) {
	const payloadLimit = 128 << 20
	d := selected.Image
	if selected.Index == "" || d.Platform == nil {
		return nil, fmt.Errorf("release executable has no selected platform")
	}
	m, err := releaseManifest(store, d, "")
	if err != nil {
		return nil, err
	}
	if m.Config.MediaType != v1.MediaTypeImageConfig || len(m.Layers) != 1 || m.Layers[0].MediaType != v1.MediaTypeImageLayerGzip || m.Layers[0].Size > payloadLimit {
		return nil, fmt.Errorf("invalid plugin platform image")
	}
	config, err := readReleaseBlob(store, m.Config)
	if err != nil {
		return nil, err
	}
	var image v1.Image
	if err := json.Unmarshal(config, &image); err != nil {
		return nil, fmt.Errorf("decode plugin image config: %w", err)
	}
	if image.OS != d.Platform.OS || image.Architecture != d.Platform.Architecture || image.Variant != d.Platform.Variant || len(image.Config.Entrypoint) != 1 || image.Config.Entrypoint[0] != "/plugin" {
		return nil, fmt.Errorf("plugin image config does not match the selected platform and entry point")
	}
	compressed, err := readReleaseBlob(store, m.Layers[0])
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("read plugin image layer: %w", err)
	}
	defer func() { _ = gz.Close() }()
	member := tar.NewReader(gz)
	header, err := member.Next()
	if err != nil {
		return nil, fmt.Errorf("read plugin image member: %w", err)
	}
	if header.Name != "plugin" || header.Typeflag != tar.TypeReg || header.Mode&0111 == 0 || header.Size < 1 || header.Size > payloadLimit {
		return nil, fmt.Errorf("plugin image has no valid executable member")
	}
	executable, err := io.ReadAll(io.LimitReader(member, header.Size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(executable)) != header.Size {
		return nil, fmt.Errorf("truncated executable member")
	}
	if _, err := member.Next(); err != io.EOF {
		return nil, fmt.Errorf("plugin image must contain only its executable")
	}
	if n, err := io.Copy(io.Discard, io.LimitReader(gz, 1)); err != nil || n != 0 {
		return nil, fmt.Errorf("invalid trailer after the plugin image archive")
	}
	return executable, nil
}
