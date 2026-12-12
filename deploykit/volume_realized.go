package deploykit

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
	"github.com/opencharly/spec/volname"
)

// volume_realized.go — the D-VOL-3 surface: a volume's realized name is its node's D-NEST-4
// foreign name, and ONE mapping turns that name into storage for every backing. The legacy
// deploy-key naming (DeployVolumePrefix/DeployStorageDir/ResolveVolumeBacking) stays in
// deploy_volume.go until the legacy `volume:` consumers move (spec#584); this file is the
// surface a plugin calls for the new `mount:` contract.

// Volume backing words — #VolumeFields.type / #DeployVolume.type.
const (
	VolumeBackingNamed     = "volume"
	VolumeBackingBind      = "bind"
	VolumeBackingEncrypted = "encrypted"
)

// DefaultVolumeBacking is the backing an unwritten type takes: #VolumeFields.type's schema default,
// a directory under the data root (D-VOL-3).
const DefaultVolumeBacking = VolumeBackingBind

// VolumeStorage is the one D-VOL-3 mapping from a volume node's realized (foreign) name to
// every backing's storage. No path or name says how the volume is used; the backing, not the
// name, decides which field a caller consumes.
type VolumeStorage struct {
	// Name is the volume node's realized (foreign) name R.
	Name string
	// EngineVolume is the engine-backed named volume: charly-R.
	EngineVolume string
	// DataDir is the bind backing's content (and the encrypted store's cipher):
	// $CHARLY_DATA_HOME/volume/R.
	DataDir string
	// EncryptedPlainDir is the plaintext mount point of an encrypted backing:
	// $CHARLY_RUNTIME_DIR/volume/R.
	EncryptedPlainDir string
}

// VolumeStorageFor maps a realized volume name to storage for every backing under the given
// roots. realName is the node's D-NEST-4 foreign name (each dot of the node's identity replaced
// by "--"), never a box or deployment key.
func VolumeStorageFor(realName, dataHome, runtimeDir string) (VolumeStorage, error) {
	if realName == "" {
		return VolumeStorage{}, fmt.Errorf("volume storage: the realized name is empty")
	}
	if strings.ContainsAny(realName, "/\\") {
		return VolumeStorage{}, fmt.Errorf("volume storage: realized name %q contains a path separator", realName)
	}
	return VolumeStorage{
		Name:              realName,
		EngineVolume:      volname.VolumeName(realName),
		DataDir:           filepath.Join(dataHome, "volume", realName),
		EncryptedPlainDir: filepath.Join(runtimeDir, "volume", realName),
	}, nil
}

// VolumeStorageForHost is VolumeStorageFor with the host's durable-data and runtime roots
// resolved through the one XDG resolver (D-STORE-1).
func VolumeStorageForHost(realName string) (VolumeStorage, error) {
	resolver := storeroot.Default()
	dataHome, err := resolver.DataDir()
	if err != nil {
		return VolumeStorage{}, fmt.Errorf("volume storage: resolve the data root: %w", err)
	}
	runtimeDir, err := resolver.Dir(storeroot.RootRuntime)
	if err != nil {
		return VolumeStorage{}, fmt.Errorf("volume storage: resolve the runtime root: %w", err)
	}
	return VolumeStorageFor(realName, dataHome, runtimeDir)
}

// Path returns the storage the backing word selects. The empty word is the #VolumeFields.type
// schema default, "bind".
func (s VolumeStorage) Path(backing string) (string, error) {
	switch backing {
	case "":
		return s.Path(DefaultVolumeBacking)
	case VolumeBackingNamed:
		return s.EngineVolume, nil
	case VolumeBackingBind:
		return s.DataDir, nil
	case VolumeBackingEncrypted:
		return s.EncryptedPlainDir, nil
	default:
		return "", fmt.Errorf("volume storage: unknown backing %q (want volume, bind or encrypted)", backing)
	}
}

// DeploymentVolumeIdentity is the D-NEST-4 dotted identity a deployment's implicit volume nodes
// are realized under: the box's dotted path plus its instance as one further segment. The deploy
// key's "/" instance separator is a display alias, not a path segment, and a volume name may not
// carry it (D-VOL-3), so it is joined with the path's own "." here.
func DeploymentVolumeIdentity(box, instance string) string {
	if instance == "" {
		return box
	}
	return box + "." + instance
}

// RealizedVolumeName returns the D-VOL-3 realized name of the volume a deployment mount targets.
// A mount naming a top-level node uses that node's foreign name; a mount with no name realizes
// the implicit inner node `<deployment>.<mountKey>` (DESIGN §17.8). deploymentIdentity is the
// dotted node identity; the D-NEST-4 foreign name replaces each dot with "--".
func RealizedVolumeName(deploymentIdentity, mountKey string, mount spec.Mount) (string, error) {
	if mount.Name != nil {
		name, ok := mount.Name.(string)
		if !ok || name == "" {
			return "", fmt.Errorf("mount %q: name must be a non-empty string or null, got %T", mountKey, mount.Name)
		}
		return foreignName(name), nil
	}
	if deploymentIdentity == "" {
		return "", fmt.Errorf("mount %q: the implicit volume needs the deployment identity", mountKey)
	}
	if mountKey == "" {
		return "", fmt.Errorf("mount: the map key names the mount point")
	}
	return foreignName(deploymentIdentity + "." + mountKey), nil
}

// foreignName is D-NEST-4: a node's identity with each dot replaced by "--". A node name never
// contains "--", so foreign names never collide.
func foreignName(identity string) string {
	return strings.ReplaceAll(identity, ".", "--")
}
