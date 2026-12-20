package artifactkit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"strings"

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
	if err := readYAMLMapping(raw); err != nil {
		return nil, fmt.Errorf("decode repository document: %w", err)
	}
	return raw, nil
}

func readYAMLMapping(raw []byte) error {
	var node map[string]yaml.Node
	if err := yaml.Unmarshal(raw, &node); err != nil {
		return err
	}
	if len(node) == 0 {
		return fmt.Errorf("expected a non-empty YAML mapping")
	}
	return nil
}

// readSchemaArchive verifies the published archive envelope without extracting it.
// CUE type checking is performed by the consumer that loads the module.
func readSchemaArchive(raw []byte) error {
	files := map[string]bool{}
	tr := tar.NewReader(bytes.NewReader(raw))
	foundCUE := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read CUE archive: %w", err)
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
			if name == "" || name == "." {
				continue
			}
		}
		if name == "." || !fs.ValidPath(name) || strings.Contains(name, "\\") {
			return fmt.Errorf("invalid CUE archive member %q", h.Name)
		}
		if files[name] {
			return fmt.Errorf("duplicate CUE archive member %q", name)
		}
		files[name] = true
		switch h.Typeflag {
		case tar.TypeDir:
		case tar.TypeReg:
			if _, err := io.Copy(io.Discard, tr); err != nil {
				return fmt.Errorf("read CUE archive member %q: %w", name, err)
			}
			if strings.HasSuffix(name, ".cue") && h.Size > 0 {
				foundCUE = true
			}
		default:
			return fmt.Errorf("unsupported CUE archive member %q", name)
		}
	}
	if !foundCUE {
		return fmt.Errorf("CUE archive has no source")
	}
	return nil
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
	// tar.Reader bounds the read by Header.Size and returns ErrUnexpectedEOF on
	// a short member. The member size above was already checked before allocation.
	executable, err := io.ReadAll(member)
	if err != nil {
		return nil, fmt.Errorf("read plugin executable: %w", err)
	}

	if _, err := member.Next(); err != io.EOF {
		return nil, fmt.Errorf("plugin image must contain only its executable")
	}
	if n, err := io.Copy(io.Discard, io.LimitReader(gz, 1)); err != nil || n != 0 {
		return nil, fmt.Errorf("invalid trailer after the plugin image archive")
	}
	return executable, nil
}
