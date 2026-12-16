package deploykit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"

	"github.com/opencharly/sdk/kit"
)

// volume_fill.go — the D-VOL-7 executor: an empty volume starts as its `from:`, a box's content
// at a guest path or a clone of another volume. The fill runs under the volume node's lock, the
// one `pull:` takes (D-VOL-4). A marker beside that lock stands while a copy runs, so a volume
// whose copy did not finish is emptied and filled again, and a volume that holds anything without
// the marker is left as it is.

// VolumeFill is one volume's `from:` content. Exactly one of BoxPath and SourceVolume names it.
type VolumeFill struct {
	Engine string
	// ImageRef is the image whose one-shot container runs the copy; for BoxPath it is also the
	// box whose content is copied. Meta is that image's metadata.
	ImageRef string
	Meta     *spec.BoxMetadata
	// Volume is the realized volume name, which keys the lock and the marker; Dest is the
	// volume's `-v` source (a host directory or an engine volume name).
	Volume string
	Dest   string
	// LockRoot is the state root the lock and the marker live under.
	LockRoot string
	// BoxPath is a guest path of ImageRef; an image carrying nothing there leaves the volume empty.
	BoxPath string
	// SourceVolume is the `-v` source of the volume to clone, which must exist.
	SourceVolume string
}

// FillVolume starts the volume as its `from:` content when it holds nothing.
func FillVolume(req VolumeFill) (err error) {
	if req.Volume == "" || req.Dest == "" || req.LockRoot == "" {
		return errors.New("volume fill: the volume name, its source and the lock root are required")
	}
	if (req.BoxPath == "") == (req.SourceVolume == "") {
		return fmt.Errorf("volume fill %q: exactly one of a box path and a source volume names the content", req.Volume)
	}
	if req.SourceVolume != "" {
		if err := volumeSourceExists(req.Engine, req.SourceVolume); err != nil {
			return fmt.Errorf("volume fill %q: the volume to clone: %w", req.Volume, err)
		}
	}

	base := filepath.Join(req.LockRoot, "volume", kit.SanitizeDeployName(req.Volume))
	marker := base + ".filling"
	// A fill of the volume holds the node lock until it ends; a volume that already holds content
	// and has no unfinished fill has nothing to seed, so the lock is tried without waiting first.
	release, err := lock.AcquireFileLock(base+".lock", false)
	if errors.Is(err, lock.ErrLockBusy) {
		if release, err = fillUnneeded(req, marker); err != nil {
			return err
		}
		if release == nil {
			return nil
		}
	} else if err != nil {
		return fmt.Errorf("volume fill %q: volume node lock: %w", req.Volume, err)
	}
	defer func() { err = errors.Join(err, release()) }()

	unfinished, statErr := fillUnfinished(marker)
	if statErr != nil {
		return fmt.Errorf("volume fill %q: %w", req.Volume, statErr)
	}
	if !unfinished {
		held, err := volumeHoldsContent(req)
		if err != nil {
			return err
		}
		if held {
			return nil
		}
		if err := os.WriteFile(marker, nil, 0o600); err != nil {
			return fmt.Errorf("volume fill %q: %w", req.Volume, err)
		}
	} else if err := dataCmdRun(kit.EngineBinary(req.Engine), req.asRoot("find", "/seed", "-mindepth", "1", "-delete")...); err != nil {
		return fmt.Errorf("volume fill %q: emptying the unfinished fill: %w", req.Volume, err)
	}

	if err := req.copy(); err != nil {
		return fmt.Errorf("volume fill %q: %w", req.Volume, err)
	}
	return os.Remove(marker)
}

// asRoot is a one-shot container command over the volume, as the container's root under the
// runtime's mapping, which reads and removes every entry whichever user wrote it. A clone's
// source is mounted beside it, read-only.
func (req VolumeFill) asRoot(command ...string) []string {
	args := []string{"run", "--rm", "--user", "0", "-v", req.Dest + ":/seed"}
	if req.SourceVolume != "" {
		args = append(args, "-v", req.SourceVolume+":/from:ro")
	}
	args = append(args, seederUserNS(req.Engine, req.Meta)...)
	return append(append(args, req.ImageRef), command...)
}

// fillUnneeded answers a fill that found the node lock held by another fill. When that fill left
// no unfinished marker and the volume already holds content, there is nothing to seed and the
// answer is (nil, nil). Otherwise the fill waits for the node lock, which serializes the two
// (D-VOL-4), and returns its release.
func fillUnneeded(req VolumeFill, marker string) (func() error, error) {
	unfinished, err := fillUnfinished(marker)
	if err != nil {
		return nil, fmt.Errorf("volume fill %q: %w", req.Volume, err)
	}
	if !unfinished {
		held, err := volumeHoldsContent(req)
		if err != nil {
			return nil, err
		}
		if held {
			return nil, nil
		}
	}
	release, err := lock.AcquireFileLock(filepath.Join(req.LockRoot, "volume", kit.SanitizeDeployName(req.Volume))+".lock", true)
	if err != nil {
		return nil, fmt.Errorf("volume fill %q: volume node lock: %w", req.Volume, err)
	}
	return release, nil
}

// fillUnfinished reports whether an earlier fill of the volume left its marker: that fill is
// repeated under the node lock.
func fillUnfinished(marker string) (bool, error) {
	_, err := os.Stat(marker)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// volumeHoldsContent reports whether the volume holds any file.
func volumeHoldsContent(req VolumeFill) (bool, error) {
	listed, err := dataCmdOutput(kit.EngineBinary(req.Engine), req.asRoot("ls", "-A", "/seed")...)
	if err != nil {
		return false, fmt.Errorf("volume fill %q: listing the volume: %w", req.Volume, err)
	}
	return len(bytes.TrimSpace(listed)) > 0, nil
}

// copy runs the one copy. A box's content is copied as the image's user, so the tree is that
// user's. A clone is copied as root, so every entry keeps its owner.
func (req VolumeFill) copy() error {
	if req.BoxPath != "" {
		return copyFromImagePath(req.Engine, req.ImageRef, req.Meta, req.BoxPath, "", req.Dest, DataProvisionMerge, true)
	}
	return dataCmdRun(kit.EngineBinary(req.Engine), req.asRoot("cp", "-a", "/from/.", "/seed/")...)
}

// volumeSourceExists refuses a source that is not there: the engine would create a missing volume
// empty, and the clone of it would pass as done.
func volumeSourceExists(engine, source string) error {
	if strings.HasPrefix(source, "/") {
		_, err := os.Stat(source)
		return err
	}
	if err := dataCmdRun(kit.EngineBinary(engine), "volume", "inspect", "--format", "{{.Name}}", source); err != nil {
		return fmt.Errorf("engine volume %s: %w", source, err)
	}
	return nil
}
