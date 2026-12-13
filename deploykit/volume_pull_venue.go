package deploykit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"

	"github.com/opencharly/sdk/kit"
)

// volume_pull_venue.go — D-PULL-1 into a volume a running deployment mounts. The rows of a mount
// with a `command` row run after the container is up, so every row reaches the volume at its guest
// path through that container, whatever backs it: url and source rows write a staging directory
// the store moves in, and a command row writes the volume itself.

// venueStaging is where a commit's files wait inside the container.
const venueStaging = "/tmp/.charly-pull"

// VenueVolume is a volume as a running container mounts it.
type VenueVolume struct {
	Engine    string
	Container string
	// Path is the guest path the volume is mounted at.
	Path string
	// Name is the realized volume name, which keys the staging directory.
	Name string
}

// VenueVolumePullEnv is env set to fill a volume through the running container: VolumeRoot is a
// staging directory under env.LockRoot, MountPath the guest path, and Store moves what the rows
// stage into the volume.
func VenueVolumePullEnv(env PullEnv, v VenueVolume) PullEnv {
	env.VolumeRoot = filepath.Join(env.LockRoot, "volume", kit.SanitizeDeployName(v.Name)+".staging")
	env.MountPath = v.Path
	env.Store = venueVolumeStore{volume: v, staging: env.VolumeRoot}
	return env
}

type venueVolumeStore struct {
	volume  VenueVolume
	staging string
}

// Prepare empties the staging directory.
func (s venueVolumeStore) Prepare() error { return engineVolumeStore{staging: s.staging}.Prepare() }

// Holds reports whether the volume holds rel.
func (s venueVolumeStore) Holds(_ context.Context, rel string) (bool, error) {
	out, err := dataCmdOutput(kit.EngineBinary(s.volume.Engine),
		s.exec(`if [ -e "$1" ]; then echo held; fi`, path.Join(s.volume.Path, rel))...)
	if err != nil {
		return false, err
	}
	return len(bytes.TrimSpace(out)) > 0, nil
}

// Commit copies the staged files into the container and moves them into the volume without
// replacing any.
func (s venueVolumeStore) Commit(context.Context) error {
	staged, err := os.ReadDir(s.staging)
	if err != nil || len(staged) == 0 {
		return err
	}
	bin := kit.EngineBinary(s.volume.Engine)
	if err := dataCmdRun(bin, s.exec(`rm -rf "$1" && mkdir -p "$1"`, venueStaging)...); err != nil {
		return err
	}
	if err := dataCmdRun(bin, "cp", s.staging+"/.", s.volume.Container+":"+venueStaging); err != nil {
		return err
	}
	if err := dataCmdRun(bin, s.exec(commitScript+` && rm -rf "$1"`, venueStaging, s.volume.Path)...); err != nil {
		return err
	}
	var errs []error
	for _, e := range staged {
		errs = append(errs, os.RemoveAll(filepath.Join(s.staging, e.Name())))
	}
	return errors.Join(errs...)
}

// exec runs script in the container, as its own user.
func (s venueVolumeStore) exec(script string, args ...string) []string {
	return append([]string{"exec", s.volume.Container, "sh", "-c", script, "sh"}, args...)
}
