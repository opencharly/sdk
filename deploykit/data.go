package deploykit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// data.go — the runtime data-provisioning mechanism (K4 lane B: relocated from charly/data.go, a
// genuinely pure host-engine mechanism with no project-loader dependency — it takes an
// already-resolved *spec.BoxMetadata + volume lists as parameters). Homed in deploykit (not kit)
// because it needs ResolvedBindMount, a deploykit-only type (kit cannot import deploykit — that
// would cycle). Consumed directly by candy/plugin-deploy-pod (pod_lifecycle_resolve.go's move) AND
// by charly core's config_image.go (group 3, not moving yet) via the deploykit_pod_aliases.go
// passthrough. provisionData is exported (ProvisionData) since it now crosses a package boundary.

// DataProvisionMode controls how ProvisionData copies files.
type DataProvisionMode string

const (
	// DataProvisionInitial copies all data into empty directories (cp -a).
	// Used by charly config for first-time setup.
	DataProvisionInitial DataProvisionMode = "initial"

	// DataProvisionMerge adds missing files without overwriting existing ones (mergeCopyScript).
	// Used by charly update to add new data while preserving user modifications.
	DataProvisionMerge DataProvisionMode = "merge"

	// DataProvisionForce overwrites all data unconditionally (cp -a).
	// Used by charly config --force-seed.
	DataProvisionForce DataProvisionMode = "force"
)

// SeederHelperImage is a small runnable image that copies data from a
// FROM-scratch data image into a named volume. Pulled lazily on first use.
// busybox:stable has cp + sh and is ~2MB.
const SeederHelperImage = "docker.io/library/busybox:stable"

// seedKind distinguishes how a data-target volume is backed at the podman
// level, because the seeding command's -v source differs: a host path for a
// bind, the full volume name for a named volume.
//
// Both kinds are seeded under the SAME user-namespace mapping as the runtime
// unit that will use them (KeepIDMapping, podman): every charly pod runs as the
// invoking user under keep-id, named volumes included (opencharly/sdk#672,
// opencharly/plugin-deploy-pod#125). A seeder that wrote with any other mapping
// left a tree the runtime user cannot write — measured: a named volume seeded
// under the standard mapping is host subuid 100999, which the keep-id runtime
// sees as uid 999 (opencharly/sdk#687).
type seedKind int

const (
	// seedKindBind — target is a host directory.
	seedKindBind seedKind = iota
	// seedKindNamed — target is a podman named volume.
	seedKindNamed
)

func (k seedKind) label() string {
	switch k {
	case seedKindBind:
		return "bind"
	case seedKindNamed:
		return "named"
	}
	return "unknown"
}

// seedTarget is the common shape used by the seeding dispatch regardless of
// volume kind.
type seedTarget struct {
	bareName string // bare volume name (no "charly-<image>-" prefix)
	kind     seedKind
	// shared marks a box-wide store mounted by every deployment of the box.
	shared bool
	// mountSource is passed to -v <src>:/seed. For bind: absolute host path.
	// For named: the full volume name (e.g. "charly-jupyter-workspace"). Podman
	// auto-discriminates based on whether the value starts with '/'.
	mountSource string
}

// Command execution seams. Tests replace these with recording stubs.
//
// dataCmdRun executes a command with stdout/stderr inherited from the parent.
// dataCmdOutput captures stdout and returns it alongside any error.
var (
	dataCmdRun = func(name string, args ...string) error {
		c := exec.Command(name, args...)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		return c.Run()
	}
	dataCmdOutput = func(name string, args ...string) ([]byte, error) {
		return exec.Command(name, args...).Output()
	}
)

// ProvisionData copies data from image staging (/data/) into the runtime
// volumes — both bind-mounted host directories AND podman named volumes.
// It matches data entries from image metadata against the resolved volume
// list by bare volume name.
//
// Volume kind determines the seeding command's -v source: bind mounts use the
// host path, named volumes the full volume name. Both seed under the runtime's
// keep-id mapping (see seedKind).
//
// For data images (FROM scratch, no shell), named-volume targets use podman's
// --mount type=image to expose the staging filesystem and a lightweight helper
// image (busybox) to run cp. Bind-mount targets use the simpler podman
// create + podman cp path.
// lockDir serializes shared-volume seeding behind a box-wide lock; pass the state root's lock
// directory. An empty lockDir skips the lock and is valid only for tests and single-instance callers.
func ProvisionData(engine string, imageRef string, meta *spec.BoxMetadata,
	bindMounts []ResolvedBindMount, namedVolumes []spec.VolumeMount,
	deployName, instance, lockDir string, mode DataProvisionMode) (int, error) {

	if len(meta.DataEntries) == 0 {
		return 0, nil
	}
	if len(bindMounts) == 0 && len(namedVolumes) == 0 {
		return 0, nil
	}

	// Build a unified targets map keyed by bare volume name. A volume
	// declared as bind wins over a named entry with the same bare name
	// (this should not happen in practice since ResolveVolumeBacking routes
	// each labelVolume to exactly one of the two slices). Instance-aware:
	// for instance deploys the volume name carries an extra <instance>
	// segment that must be stripped along with the image prefix —
	// BareVolumeName does both. Pre-fix this site used a bare TrimPrefix
	// that only stripped the image segment, so instance-rewritten volumes
	// (e.g. charly-versa-ecovoyage-workspace) reduced to `ecovoyage-workspace`
	// and never matched data entries whose `volume:` field is `workspace`,
	// causing the seeder to silently skip every data entry on every
	// instance deploy.
	targets := make(map[string]seedTarget, len(bindMounts)+len(namedVolumes))
	for _, nv := range namedVolumes {
		boxName := deployName
		if nv.Sharing == "shared" {
			boxName = meta.Box
		}
		bare := kit.BareVolumeName(nv.VolumeName, boxName, instance)
		targets[bare] = seedTarget{
			bareName:    bare,
			kind:        seedKindNamed,
			mountSource: nv.VolumeName,
			shared:      nv.Sharing == "shared",
		}
	}
	for _, bm := range bindMounts {
		targets[bm.Name] = seedTarget{
			bareName:    bm.Name,
			kind:        seedKindBind,
			mountSource: bm.HostPath,
			shared:      bm.Shared,
		}
	}

	// A shared store is seeded by every deployment of the box; serialize the seed so two
	// instances cannot interleave a copy. The lock is box-wide and lives in the state root.
	hasShared := false
	for _, t := range targets {
		if t.shared {
			hasShared = true
			break
		}
	}
	if hasShared && lockDir != "" {
		release, err := kit.AcquireFileLock(filepath.Join(lockDir, "seed-shared-"+kit.SanitizeDeployName(meta.Box)+".lock"), true)
		if err != nil {
			return 0, err
		}
		defer func() { _ = release() }()
	}

	seeded := 0
	for _, entry := range meta.DataEntries {
		target, ok := targets[entry.Volume]
		if !ok {
			// Surface the typo rather than silently dropping the entry.
			// This catches cases where a candy declares data: volume: <name>
			// but the bare name doesn't match any volume in the composed
			// image. charly validate also catches this at build time, but this
			// is the runtime safety net.
			fmt.Fprintf(os.Stderr,
				"  data entry references unknown volume %q (candy=%s, staging=%s) — skipping\n",
				entry.Volume, entry.Candy, entry.Staging)
			continue
		}

		// Human-readable label for diagnostics (volume + dest + kind)
		displayName := entry.Volume
		if entry.Dest != "" {
			displayName = entry.Volume + "/" + entry.Dest
		}
		displayName = displayName + " (" + target.kind.label() + ")"

		entryMode := mode
		if target.shared && entryMode == DataProvisionForce {
			fmt.Fprintf(os.Stderr, "  %s: shared store, forcing merge (no overwrite)\n", displayName)
			entryMode = DataProvisionMerge
		}

		// Gate on mode.
		//
		// For bind targets we check the per-entry subdirectory so that
		// multiple entries with distinct Dest values each get their own
		// emptiness check. For named targets we check the volume root —
		// there's no cheap host-side view of sub-paths inside a named
		// volume without exec'ing into a container, and the practical
		// semantic ("treat the whole volume as empty on first seed") is
		// sufficient for the primary use case.
		switch entryMode {
		case DataProvisionInitial:
			var empty bool
			switch target.kind {
			case seedKindBind:
				checkPath := target.mountSource
				if entry.Dest != "" {
					checkPath = checkPath + "/" + entry.Dest
				}
				empty = isDirEmpty(checkPath)
			case seedKindNamed:
				empty = volumeIsEmpty(engine, target.mountSource)
			}
			if !empty {
				fmt.Fprintf(os.Stderr, "  %s: skipping (not empty)\n", displayName)
				continue
			}
		case DataProvisionMerge:
			// Always attempt merge (mergeCopyScript is safe on non-empty dirs)
		case DataProvisionForce:
			// Always copy (overwrites existing)
		}

		fmt.Fprintf(os.Stderr, "  %s: provisioning from %s ...\n", displayName, entry.Staging)

		// For bind targets, ensure the host directory exists. Named
		// volumes are created implicitly by podman on first -v use.
		if target.kind == seedKindBind {
			hostPath := target.mountSource
			if entry.Dest != "" {
				hostPath = hostPath + "/" + entry.Dest
			}
			if err := os.MkdirAll(hostPath, 0755); err != nil {
				return seeded, fmt.Errorf("creating directory %s: %w", hostPath, err)
			}
		}

		var err error
		if meta.DataImage {
			err = provisionFromScratchImage(engine, imageRef, meta, entry, target, entryMode)
		} else {
			err = provisionFromRunnableImage(engine, imageRef, meta, entry, target, entryMode)
		}
		if err != nil {
			return seeded, fmt.Errorf("provisioning %s: %w", displayName, err)
		}

		fmt.Fprintf(os.Stderr, "  %s: done\n", displayName)
		seeded++
	}

	return seeded, nil
}

// seederUserNS is the user-namespace argument a seeding container runs under: the runtime unit's
// own keep-id mapping on podman (KeepIDMapping), for every target kind, so the seeded tree is
// owned by the user the pod runs as. Other engines carry no keep-id here (the quadlet renderer is
// podman-only; their emitters decide their mapping themselves).
func seederUserNS(engine string, meta *spec.BoxMetadata) []string {
	if engine != "podman" {
		return nil
	}
	return []string{"--userns=" + KeepIDMapping(meta.UID, meta.GID)}
}

// provisionFromRunnableImage copies data from a regular (runnable) image
// by running a temporary container with cp. Dispatches on target.kind to
// get the correct -v source; both kinds run under the runtime's mapping.
func provisionFromRunnableImage(engine string, imageRef string, meta *spec.BoxMetadata,
	entry spec.LabelDataEntry, target seedTarget, mode DataProvisionMode) error {
	return copyFromImagePath(engine, imageRef, meta, entry.Staging, entry.Dest, target.mountSource, mode, false)
}

// copyScript is the POSIX script the seeding container runs: $1 is the source path (ending in
// one slash), $2 the destination directory. An optional copy of a source the image does not carry
// succeeds without copying.
func copyScript(cpFlag string, optional bool) string {
	script := `mkdir -p "$2" && ` + cpFlag + ` "$1". "$2"/ 2>&1`
	if optional {
		script = `[ -d "$1" ] || exit 0; ` + script
	}
	return script
}

// mergeCopyScript is the POSIX script a merge copy runs: $1 is the source directory, $2 the
// destination directory. It copies every entry the destination lacks, at every depth, and never
// overwrites an entry already there. A busybox `cp -n` skips an existing directory whole (and
// `cp -n src/. dst/` copies nothing when dst exists), so the script walks the source with `find`
// and copies one missing entry at a time; cpCmd is the copy command for one entry (`cp -a` from a
// runnable image, `cp -dR` from the scratch-data helper).
func mergeCopyScript(cpCmd string, optional bool) string {
	script := `mkdir -p "$2" && cd "$1" && find . -mindepth 1 | while IFS= read -r p; do ` +
		`if [ -d "$p" ] && [ ! -L "$p" ]; then mkdir -p "$2/$p" || exit 1; ` +
		`elif [ ! -e "$2/$p" ] && [ ! -L "$2/$p" ]; then ` + cpCmd + ` "$p" "$2/$p" 2>&1 || exit 1; ` +
		`fi; done`
	if optional {
		script = `[ -d "$1" ] || exit 0; ` + script
	}
	return script
}

// copyFromImagePath is the one command that copies a path of a runnable image into a mounted
// directory. mountSource is the `-v` source (a host path or a volume name), srcPath the image's
// path whose content is copied, and dest an optional subdirectory of the mount. With optional set
// an image that carries nothing at srcPath copies nothing and succeeds; otherwise the missing
// path is the copy's error.
func copyFromImagePath(engine, imageRef string, meta *spec.BoxMetadata, srcPath, dest, mountSource string, mode DataProvisionMode, optional bool) error {
	binary := kit.EngineBinary(engine)

	script := copyScript("cp -a", optional)
	if mode == DataProvisionMerge {
		script = mergeCopyScript("cp -a", optional) // no-clobber: add missing entries, keep existing
	}

	// In-container destination. dest subdirs are made explicit via
	// mkdir so the cp always targets an existing directory.
	contDest := "/seed"
	if dest != "" {
		contDest = "/seed/" + dest
	}
	// `<srcPath>/.` copies the directory's content: the path always ends in one slash.
	srcPath = strings.TrimRight(srcPath, "/") + "/"

	// The image's own user runs the copy under the runtime's mapping, so cp -a's preserved
	// ownership (the image user) IS the runtime user — for a bind and a named volume alike.
	userns := seederUserNS(engine, meta)
	args := make([]string, 0, 12+len(userns))
	args = append(args, binary, "run", "--rm", "-v", mountSource+":/seed")
	args = append(args, userns...)

	// POSIX `sh`, not bash: this runs inside the USER'S data image, which may be
	// busybox-based with no /bin/bash — the same assumption the Containerfile emitter
	// was fixed for. The script is pure POSIX, and the two paths reach it as positional
	// arguments ($1 the source, $2 the destination), never interpolated into its text.
	args = append(args, imageRef, "sh", "-c", script, "sh", srcPath, contDest)

	return dataCmdRun(args[0], args[1:]...)
}

// provisionFromScratchImage copies data from a scratch-based data image.
// Bind-mount targets use the simple podman create + podman cp path. Named-
// volume targets use podman run with --mount type=image to expose the
// scratch image's filesystem and a lightweight helper image (busybox) as
// the runnable side, since scratch images have no shell and podman cp
// cannot target a named volume directly.
func provisionFromScratchImage(engine string, imageRef string, meta *spec.BoxMetadata,
	entry spec.LabelDataEntry, target seedTarget, mode DataProvisionMode) error {

	if target.kind == seedKindBind {
		hostPath := target.mountSource
		if entry.Dest != "" {
			hostPath = hostPath + "/" + entry.Dest
		}
		return provisionFromScratchImageToHost(engine, imageRef, entry, hostPath)
	}

	// Named-volume path.
	if err := ensureSeederHelperImage(engine); err != nil {
		return fmt.Errorf("pulling seeder helper image: %w", err)
	}

	binary := kit.EngineBinary(engine)

	// ⚑ No ownership preservation here (busybox `-a` = `-dpR`; this is `-dR`). The staging tree
	// is an IMAGE MOUNT, which the engine does not remap for keep-id, so its files carry the
	// image's raw ids (measured: image uid 1000 reads as 999 under keep-id:uid=1000) — preserving
	// them would hand the runtime user a tree it cannot write, and as the deploy user `cp -a`
	// cannot preserve them anyway ("can't preserve ownership", exit 1). The copy therefore runs AS
	// the deploy user, under the runtime's mapping, and every entry it creates is that user's;
	// modes are kept (measured 755/644). Merge mode runs mergeCopyScript("cp -dR"): one missing
	// entry at a time, because busybox `cp -n` skips an existing directory whole.
	script := copyScript("cp -dR", false)
	if mode == DataProvisionMerge {
		script = mergeCopyScript("cp -dR", false)
	}

	contDest := "/seed"
	if entry.Dest != "" {
		contDest = "/seed/" + entry.Dest
	}
	src := "/staging" + strings.TrimRight(entry.Staging, "/") + "/"

	args := []string{binary, "run", "--rm"}
	args = append(args, seederUserNS(engine, meta)...)
	if engine == "podman" {
		args = append(args, "--user", fmt.Sprintf("%d:%d", meta.UID, meta.GID))
	}
	args = append(args,
		"-v", target.mountSource+":/seed",
		"--mount", "type=image,src="+imageRef+",dst=/staging,rw=false",
		SeederHelperImage, "sh", "-c", script, "sh", src, contDest,
	)

	return dataCmdRun(args[0], args[1:]...)
}

// provisionFromScratchImageToHost is the original podman create + podman cp
// path, preserved for bind-mount targets where podman cp can write directly
// to the host filesystem. Named-volume targets cannot use this path because
// podman cp requires a host-visible destination.
func provisionFromScratchImageToHost(engine string, imageRef string,
	entry spec.LabelDataEntry, hostPath string) error {
	binary := kit.EngineBinary(engine)
	containerName := fmt.Sprintf("charly-data-seed-%d", os.Getpid())

	// Create a throwaway container from the scratch image. It doesn't need
	// to run — we only need a filesystem view to cp from.
	if err := dataCmdRun(binary, "create", "--name", containerName, imageRef); err != nil {
		return fmt.Errorf("creating container: %w", err)
	}
	defer func() { _ = dataCmdRun(binary, "rm", containerName) }()

	src := fmt.Sprintf("%s:%s.", containerName, entry.Staging)
	return dataCmdRun(binary, "cp", src, hostPath+"/")
}

// ensureSeederHelperImage lazily pulls the seeder helper image if it's not
// already present locally. The helper is used only for seeding a named
// volume from a FROM-scratch data image; every other seeding path uses the
// target image's own filesystem.
func ensureSeederHelperImage(engine string) error {
	binary := kit.EngineBinary(engine)
	// Cheap "already present?" check — image exists returns 0 if the
	// image is in local storage.
	if err := dataCmdRun(binary, "image", "exists", SeederHelperImage); err == nil {
		return nil
	}
	return dataCmdRun(binary, "pull", SeederHelperImage)
}

// isDirEmpty returns true if the directory is empty, doesn't exist, or is not a directory.
func isDirEmpty(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return true // treat errors (including not-exist) as empty
	}
	return len(entries) == 0
}

// volumeIsEmpty returns true if the named podman volume does not exist, its
// mountpoint is unreadable, or the mountpoint directory contains no entries.
// Consistent with isDirEmpty's "treat errors as empty" semantics — used only
// by DataProvisionInitial gating, where the safe behavior on ambiguity is
// to attempt the seed (the cp itself will report any failure).
func volumeIsEmpty(engine, volumeName string) bool {
	binary := kit.EngineBinary(engine)
	out, err := dataCmdOutput(binary, "volume", "inspect",
		"--format", "{{.Mountpoint}}", volumeName)
	if err != nil {
		return true // volume doesn't exist yet
	}
	mp := strings.TrimSpace(string(out))
	if mp == "" {
		return true
	}
	return isDirEmpty(mp)
}
