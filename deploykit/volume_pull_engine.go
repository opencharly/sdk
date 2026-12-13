package deploykit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/opencharly/spec/spec"

	"github.com/opencharly/sdk/kit"
)

// volume_pull_engine.go — D-PULL-1 into an engine volume. Such a volume has no directory the host
// can rely on (the engine gives one that a container created to a subordinate user), so the rows
// write into a staging directory and one-shot containers read and write the volume, as the
// `from:` fill does (volume_fill.go).

// EngineVolume is an engine volume a pull fills, and the box whose containers reach it.
type EngineVolume struct {
	Engine   string
	ImageRef string
	Meta     *spec.BoxMetadata
	// Name is the realized volume name.
	Name string
}

// EngineVolumePullEnv is env set to fill an engine volume: VolumeRoot is a staging directory
// under env.LockRoot, and Store moves what the rows write there into the volume.
func EngineVolumePullEnv(env PullEnv, v EngineVolume) PullEnv {
	env.VolumeRoot = filepath.Join(env.LockRoot, "volume", kit.SanitizeDeployName(v.Name)+".staging")
	env.Store = engineVolumeStore{volume: v, staging: env.VolumeRoot}
	return env
}

type engineVolumeStore struct {
	volume  EngineVolume
	staging string
}

// Prepare empties the staging directory, so a file a stopped run left half written never reaches
// the volume.
func (s engineVolumeStore) Prepare() error {
	if err := os.RemoveAll(s.staging); err != nil {
		return err
	}
	return os.MkdirAll(s.staging, 0o755)
}

// Holds reports whether the volume holds rel.
func (s engineVolumeStore) Holds(_ context.Context, rel string) (bool, error) {
	out, err := dataCmdOutput(kit.EngineBinary(s.volume.Engine),
		s.run(nil, `if [ -e "/seed/$1" ]; then echo held; fi`, rel)...)
	if err != nil {
		return false, err
	}
	return len(bytes.TrimSpace(out)) > 0, nil
}

// commitScript copies the staged tree ($1) into the volume ($2), never replacing a file. Each file
// is copied under a temporary name and then renamed, so a stopped commit leaves no partial file
// under a name that counts as present.
const commitScript = `cd "$1" &&
find . -type d -exec sh -c 'to=$1; shift; for d; do mkdir -p "$to/$d" || exit 1; done' sh "$2" {} + &&
find . ! -type d -exec sh -c 'to=$1; shift; for f; do [ -e "$to/$f" ] || { cp -a "$f" "$to/$f.charly-pull" && mv -f "$to/$f.charly-pull" "$to/$f"; } || exit 1; done' sh "$2" {} +`

// Commit moves the staged files into the volume and leaves the staging directory empty.
func (s engineVolumeStore) Commit(context.Context) error {
	staged, err := os.ReadDir(s.staging)
	if err != nil || len(staged) == 0 {
		return err
	}
	if err := dataCmdRun(kit.EngineBinary(s.volume.Engine),
		s.run([]string{"-v", s.staging + ":/from:ro,z"}, commitScript, "/from", "/seed")...); err != nil {
		return err
	}
	var errs []error
	for _, e := range staged {
		errs = append(errs, os.RemoveAll(filepath.Join(s.staging, e.Name())))
	}
	return errors.Join(errs...)
}

// run is a one-shot container over the volume, as the box's user under the runtime's mapping.
func (s engineVolumeStore) run(mounts []string, script string, args ...string) []string {
	out := append([]string{"run", "--rm", "-v", s.volume.Name + ":/seed"}, mounts...)
	out = append(out, seederUserNS(s.volume.Engine, s.volume.Meta)...)
	out = append(out, s.volume.ImageRef, "sh", "-c", script, "sh")
	return append(out, args...)
}
