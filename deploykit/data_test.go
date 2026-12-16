package deploykit

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// recordedCall captures a single stubbed exec invocation for later assertion.
type recordedCall struct {
	name string
	args []string
}

// fakeRunner is a drop-in replacement for dataCmdRun and dataCmdOutput that
// records every invocation and lets tests supply canned return values via
// the optional handlers.
type fakeRunner struct {
	calls      []recordedCall
	runHandler func(name string, args ...string) error
	outHandler func(name string, args ...string) ([]byte, error)
}

func (f *fakeRunner) run(name string, args ...string) error {
	f.calls = append(f.calls, recordedCall{name: name, args: append([]string{}, args...)})
	if f.runHandler != nil {
		return f.runHandler(name, args...)
	}
	return nil
}

func (f *fakeRunner) output(name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, recordedCall{name: name, args: append([]string{}, args...)})
	if f.outHandler != nil {
		return f.outHandler(name, args...)
	}
	return nil, nil
}

// installFakeRunner swaps the package-level command seams for the duration
// of a single test. It is safe against test parallelism only if tests don't
// share the seam, which they don't — each test gets its own fake.
func installFakeRunner(t *testing.T) *fakeRunner {
	t.Helper()
	fake := &fakeRunner{}
	origRun := dataCmdRun
	origOut := dataCmdOutput
	dataCmdRun = fake.run
	dataCmdOutput = fake.output
	t.Cleanup(func() {
		dataCmdRun = origRun
		dataCmdOutput = origOut
	})
	return fake
}

// findRunCall returns the first recorded `podman run` call, or nil if none.
func (f *fakeRunner) findRunCall() *recordedCall {
	for i := range f.calls {
		if f.calls[i].name == "podman" && len(f.calls[i].args) > 0 && f.calls[i].args[0] == "run" {
			return &f.calls[i]
		}
	}
	return nil
}

// containsArg returns true if the call's args contain the given token.
func (c *recordedCall) containsArg(token string) bool {
	return slices.Contains(c.args, token)
}

// containsSubstring returns true if any arg contains the given substring.
// Useful for asserting on the inline bash -c script body.
func (c *recordedCall) containsSubstring(s string) bool {
	for _, a := range c.args {
		if strings.Contains(a, s) {
			return true
		}
	}
	return false
}

func makeJupyterMeta(dataImage bool) *spec.BoxMetadata {
	return &spec.BoxMetadata{
		Box: "jupyter",
		UID: 1000,
		GID: 1000,
		DataEntries: []spec.LabelDataEntry{
			{
				Volume:  "workspace",
				Staging: "/data/workspace/",
				Candy:   "notebook-templates",
			},
		},
		DataImage: dataImage,
	}
}

func TestProvisionDataNoEntries(t *testing.T) {
	fake := installFakeRunner(t)
	meta := &spec.BoxMetadata{Box: "jupyter"}

	n, err := ProvisionData("podman", "jupyter-img", meta, nil, nil, "jupyter", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 seeded, got %d", n)
	}
	if len(fake.calls) != 0 {
		t.Errorf("expected no commands, got %d calls", len(fake.calls))
	}
}

func TestProvisionDataNoVolumes(t *testing.T) {
	fake := installFakeRunner(t)
	meta := makeJupyterMeta(false)

	n, err := ProvisionData("podman", "jupyter-img", meta, nil, nil, "jupyter", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 seeded, got %d", n)
	}
	if len(fake.calls) != 0 {
		t.Errorf("expected no commands, got %d calls", len(fake.calls))
	}
}

func TestProvisionDataBindOnly_InitialEmpty(t *testing.T) {
	fake := installFakeRunner(t)
	hostDir := t.TempDir()
	meta := makeJupyterMeta(false)
	bindMounts := []ResolvedBindMount{
		{Name: "workspace", HostPath: hostDir, ContPath: "/workspace"},
	}

	n, err := ProvisionData("podman", "jupyter-img", meta, bindMounts, nil, "jupyter", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 seeded, got %d", n)
	}
	runCall := fake.findRunCall()
	if runCall == nil {
		t.Fatal("expected a `podman run` call, got none")
	}
	if !runCall.containsArg("-v") || !runCall.containsArg(hostDir+":/seed") {
		t.Errorf("expected -v %s:/seed, got args=%v", hostDir, runCall.args)
	}
	if !runCall.containsSubstring("--userns=keep-id:uid=1000,gid=1000") {
		t.Errorf("expected --userns=keep-id:uid=1000,gid=1000 for bind mount, got args=%v", runCall.args)
	}
	if !runCall.containsSubstring(`cp -a "$1". "$2"/`) || !runCall.containsArg("/data/workspace/") || !runCall.containsArg("/seed") {
		t.Errorf("expected the copy script over source /data/workspace/ and destination /seed, got args=%v", runCall.args)
	}
}

func TestProvisionDataBindOnly_InitialNonEmpty(t *testing.T) {
	fake := installFakeRunner(t)
	hostDir := t.TempDir()
	// Make the dir non-empty so DataProvisionInitial skips it.
	if err := os.WriteFile(filepath.Join(hostDir, "user-file.ipynb"), []byte("x"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	meta := makeJupyterMeta(false)
	bindMounts := []ResolvedBindMount{
		{Name: "workspace", HostPath: hostDir},
	}

	n, err := ProvisionData("podman", "jupyter-img", meta, bindMounts, nil, "jupyter", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 seeded (target not empty), got %d", n)
	}
	if fake.findRunCall() != nil {
		t.Errorf("expected no podman run, got calls=%v", fake.calls)
	}
}

func TestProvisionDataBindOnly_Merge(t *testing.T) {
	fake := installFakeRunner(t)
	hostDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(hostDir, "existing.ipynb"), []byte("x"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	meta := makeJupyterMeta(false)
	bindMounts := []ResolvedBindMount{{Name: "workspace", HostPath: hostDir}}

	n, err := ProvisionData("podman", "jupyter-img", meta, bindMounts, nil, "jupyter", "", "", DataProvisionMerge)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 seeded in merge mode, got %d", n)
	}
	runCall := fake.findRunCall()
	if runCall == nil {
		t.Fatal("expected podman run in merge mode")
	}
	if !runCall.containsSubstring(`cp -a "$p" "$2/$p"`) || !runCall.containsSubstring("find . -mindepth 1") {
		t.Errorf("expected the per-entry merge copy for merge mode, got args=%v", runCall.args)
	}
}

func TestProvisionDataNamedOnly_InitialEmpty(t *testing.T) {
	fake := installFakeRunner(t)
	// volumeIsEmpty is stubbed to return a tempdir path, which is empty.
	mountDir := t.TempDir()
	fake.outHandler = func(name string, args ...string) ([]byte, error) {
		if name == "podman" && len(args) >= 2 && args[0] == "volume" && args[1] == "inspect" {
			return []byte(mountDir + "\n"), nil
		}
		return nil, nil
	}

	meta := makeJupyterMeta(false)
	namedVolumes := []spec.VolumeMount{
		{VolumeName: "charly-jupyter-workspace", ContainerPath: "/workspace"},
	}

	n, err := ProvisionData("podman", "jupyter-img", meta, nil, namedVolumes, "jupyter", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 seeded, got %d", n)
	}
	runCall := fake.findRunCall()
	if runCall == nil {
		t.Fatal("expected podman run for named volume")
	}
	if !runCall.containsArg("charly-jupyter-workspace:/seed") {
		t.Errorf("expected -v charly-jupyter-workspace:/seed, got args=%v", runCall.args)
	}
	// Critical: a named volume is seeded under the RUNTIME's keep-id mapping — every podman pod
	// runs as the invoking user, named volumes included. Seeded under the standard mapping the tree
	// is host subuid 100999, which the keep-id runtime sees as uid 999 and cannot write
	// (opencharly/sdk#687).
	if !runCall.containsArg("--userns=keep-id:uid=1000,gid=1000") {
		t.Errorf("named volume must be seeded under the runtime's keep-id mapping, got args=%v", runCall.args)
	}
}

func TestProvisionDataNamedOnly_InitialNonEmpty(t *testing.T) {
	fake := installFakeRunner(t)
	mountDir := t.TempDir()
	// Put a file so volumeIsEmpty returns false.
	if err := os.WriteFile(filepath.Join(mountDir, "user.ipynb"), []byte("x"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	fake.outHandler = func(name string, args ...string) ([]byte, error) {
		return []byte(mountDir + "\n"), nil
	}

	meta := makeJupyterMeta(false)
	namedVolumes := []spec.VolumeMount{{VolumeName: "charly-jupyter-workspace"}}

	n, err := ProvisionData("podman", "jupyter-img", meta, nil, namedVolumes, "jupyter", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 seeded (named volume non-empty), got %d", n)
	}
	if fake.findRunCall() != nil {
		t.Errorf("expected no podman run, got calls=%v", fake.calls)
	}
}

func TestProvisionDataNamedOnly_Merge(t *testing.T) {
	fake := installFakeRunner(t)
	meta := makeJupyterMeta(false)
	namedVolumes := []spec.VolumeMount{{VolumeName: "charly-jupyter-workspace"}}

	n, err := ProvisionData("podman", "jupyter-img", meta, nil, namedVolumes, "jupyter", "", "", DataProvisionMerge)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 seeded in merge mode, got %d", n)
	}
	runCall := fake.findRunCall()
	if runCall == nil {
		t.Fatal("expected podman run in merge mode for named volume")
	}
	if !runCall.containsSubstring(`cp -a "$p" "$2/$p"`) || !runCall.containsSubstring("find . -mindepth 1") {
		t.Errorf("expected the per-entry merge copy, got args=%v", runCall.args)
	}
}

// TestProvisionDataSharedNamed_ForceDowngradesToMerge: a shared named volume is resolved
// from its box identity (not the deploy name), seeded through the shared volume name, and a
// force seed is downgraded to merge so it never overwrites the box's common store.
func TestProvisionDataSharedNamed_ForceDowngradesToMerge(t *testing.T) {
	fake := installFakeRunner(t)
	mountDir := t.TempDir()
	fake.outHandler = func(name string, args ...string) ([]byte, error) {
		if name == "podman" && len(args) >= 2 && args[0] == "volume" && args[1] == "inspect" {
			return []byte(mountDir + "\n"), nil
		}
		return nil, nil
	}

	meta := &spec.BoxMetadata{
		Box:         "app",
		DataEntries: []spec.LabelDataEntry{{Volume: "models", Staging: "/data/models"}},
	}
	namedVolumes := []spec.VolumeMount{
		{VolumeName: "charly-shared-app-models", ContainerPath: "/models", Sharing: "shared"},
	}

	n, err := ProvisionData("podman", "app-img", meta, nil, namedVolumes, "app", "", t.TempDir(), DataProvisionForce)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 seeded, got %d", n)
	}
	runCall := fake.findRunCall()
	if runCall == nil {
		t.Fatal("expected podman run for the shared named volume")
	}
	if !runCall.containsArg("charly-shared-app-models:/seed") {
		t.Errorf("expected -v charly-shared-app-models:/seed, got args=%v", runCall.args)
	}
	if !runCall.containsSubstring(`cp -a "$p" "$2/$p"`) {
		t.Errorf("shared force seed must downgrade to the per-entry merge copy, got args=%v", runCall.args)
	}
}

func TestProvisionDataMixed(t *testing.T) {
	fake := installFakeRunner(t)
	bindDir := t.TempDir()
	mountDir := t.TempDir()
	fake.outHandler = func(name string, args ...string) ([]byte, error) {
		return []byte(mountDir + "\n"), nil
	}

	meta := &spec.BoxMetadata{
		Box: "multi",
		UID: 1000,
		GID: 1000,
		DataEntries: []spec.LabelDataEntry{
			{Volume: "workspace", Staging: "/data/workspace/", Candy: "a"},
			{Volume: "models", Staging: "/data/models/", Candy: "b"},
		},
	}
	bindMounts := []ResolvedBindMount{
		{Name: "workspace", HostPath: bindDir},
	}
	namedVolumes := []spec.VolumeMount{
		{VolumeName: "charly-multi-models"},
	}

	n, err := ProvisionData("podman", "multi-img", meta, bindMounts, namedVolumes, "multi", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 2 {
		t.Errorf("expected 2 seeded (bind + named), got %d", n)
	}

	var sawBindCall, sawNamedCall bool
	for _, c := range fake.calls {
		if c.name != "podman" || len(c.args) == 0 || c.args[0] != "run" {
			continue
		}
		if c.containsArg(bindDir + ":/seed") {
			sawBindCall = true
			if !c.containsSubstring("--userns=keep-id") {
				t.Errorf("bind run missing keep-id: %v", c.args)
			}
		}
		if c.containsArg("charly-multi-models:/seed") {
			sawNamedCall = true
			if !c.containsSubstring("--userns=keep-id") {
				t.Errorf("named run missing the runtime's keep-id mapping: %v", c.args)
			}
		}
	}
	if !sawBindCall {
		t.Error("expected a podman run with the bind dir")
	}
	if !sawNamedCall {
		t.Error("expected a podman run with the named volume")
	}
}

func TestProvisionDataUnknownVolumeWarns(t *testing.T) {
	fake := installFakeRunner(t)
	// Capture stderr to assert the warning is printed.
	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = oldStderr })

	meta := &spec.BoxMetadata{
		Box: "jupyter",
		DataEntries: []spec.LabelDataEntry{
			{Volume: "typo-name", Staging: "/data/typo/", Candy: "notebook-templates"},
		},
	}
	bindMounts := []ResolvedBindMount{{Name: "workspace", HostPath: t.TempDir()}}

	n, err := ProvisionData("podman", "jupyter-img", meta, bindMounts, nil, "jupyter", "", "", DataProvisionInitial)
	_ = w.Close()
	captured := make([]byte, 4096)
	nb, _ := r.Read(captured)
	stderrOutput := string(captured[:nb])

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 seeded (unknown volume), got %d", n)
	}
	if fake.findRunCall() != nil {
		t.Errorf("expected no podman run for unknown volume, got calls=%v", fake.calls)
	}
	if !strings.Contains(stderrOutput, "typo-name") {
		t.Errorf("expected stderr to mention unknown volume name, got: %q", stderrOutput)
	}
	if !strings.Contains(stderrOutput, "unknown volume") {
		t.Errorf("expected stderr to say 'unknown volume', got: %q", stderrOutput)
	}
}

func TestProvisionDataScratchImageNamedVolume(t *testing.T) {
	fake := installFakeRunner(t)
	// Simulate the helper image not being present on first check, so
	// ensureSeederHelperImage falls through to `podman pull`.
	fake.runHandler = func(name string, args ...string) error {
		if len(args) >= 2 && args[0] == "image" && args[1] == "exists" {
			return os.ErrNotExist // non-nil → trigger pull
		}
		return nil
	}
	meta := makeJupyterMeta(true) // DataImage = true
	namedVolumes := []spec.VolumeMount{{VolumeName: "charly-jupyter-workspace"}}

	n, err := ProvisionData("podman", "scratch-data-img", meta, nil, namedVolumes, "jupyter", "", "", DataProvisionMerge)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 seeded, got %d", n)
	}

	// Must have pulled the helper image
	var sawPull, sawRunWithMount bool
	for _, c := range fake.calls {
		if c.name == "podman" && len(c.args) >= 2 && c.args[0] == "pull" && c.args[1] == SeederHelperImage {
			sawPull = true
		}
		if c.name == "podman" && len(c.args) > 0 && c.args[0] == "run" {
			if c.containsSubstring("type=image,src=scratch-data-img") {
				sawRunWithMount = true
				// The staging image mount is NOT remapped under keep-id (its files read as uid
				// 999), so the copy runs AS the deploy user under the runtime's mapping and must
				// not preserve the staging ownership (opencharly/sdk#687).
				if !c.containsArg("--userns=keep-id:uid=1000,gid=1000") || !c.containsArg("--user") || !c.containsArg("1000:1000") {
					t.Errorf("scratch named-volume seed must run as the deploy user under keep-id: %v", c.args)
				}
				if !c.containsSubstring(`cp -dR "$p" "$2/$p"`) || !c.containsSubstring("find . -mindepth 1") || c.containsSubstring("cp -a") {
					t.Errorf("scratch named-volume merge must be a per-entry copy without preserving ownership (cp -dR): %v", c.args)
				}
				if !c.containsArg("/staging/data/workspace/") || !c.containsArg("/seed") {
					t.Errorf("scratch named-volume merge must pass the staging source and the destination as arguments: %v", c.args)
				}
			}
			if !c.containsArg(SeederHelperImage) {
				t.Errorf("scratch named-volume run missing helper image %q: %v", SeederHelperImage, c.args)
			}
		}
	}
	if !sawPull {
		t.Error("expected `podman pull` of helper image")
	}
	if !sawRunWithMount {
		t.Error("expected `podman run` with --mount type=image,src=scratch-data-img")
	}
}

// TestProvisionDataScratchImageNamedVolumeInitial pins the INITIAL-mode data-image seed — the
// path `charly config` takes on first setup — to the same contract as merge: it runs as the deploy
// user under the runtime's keep-id mapping and copies without preserving the staging mount's
// raw ownership (`cp -dR`, never `cp -a`), so the runtime user owns what it seeded
// (opencharly/sdk#687).
func TestProvisionDataScratchImageNamedVolumeInitial(t *testing.T) {
	fake := installFakeRunner(t)
	meta := makeJupyterMeta(true) // DataImage = true
	namedVolumes := []spec.VolumeMount{{VolumeName: "charly-jupyter-workspace"}}

	if _, err := ProvisionData("podman", "scratch-data-img", meta, nil, namedVolumes, "jupyter", "", "", DataProvisionInitial); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var sawSeed bool
	for _, c := range fake.calls {
		if c.name != "podman" || len(c.args) == 0 || c.args[0] != "run" || !c.containsSubstring("type=image,src=scratch-data-img") {
			continue
		}
		sawSeed = true
		if !c.containsArg("--userns=keep-id:uid=1000,gid=1000") || !c.containsArg("--user") || !c.containsArg("1000:1000") {
			t.Errorf("initial scratch named-volume seed must run as the deploy user under keep-id: %v", c.args)
		}
		if !c.containsSubstring(`cp -dR "$1". "$2"/`) || c.containsSubstring("find . -mindepth 1") || c.containsSubstring("cp -a") {
			t.Errorf("initial scratch named-volume seed must copy the whole tree without preserving ownership (cp -dR): %v", c.args)
		}
		if !c.containsArg("/staging/data/workspace/") || !c.containsArg("/seed") {
			t.Errorf("initial scratch named-volume seed must pass the staging source and the destination as arguments: %v", c.args)
		}
	}
	if !sawSeed {
		t.Error("expected the initial seed `podman run` with --mount type=image,src=scratch-data-img")
	}
}

func TestProvisionDataScratchImageBindMount(t *testing.T) {
	fake := installFakeRunner(t)
	hostDir := t.TempDir()
	meta := makeJupyterMeta(true)
	bindMounts := []ResolvedBindMount{{Name: "workspace", HostPath: hostDir}}

	n, err := ProvisionData("podman", "scratch-data-img", meta, bindMounts, nil, "jupyter", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 seeded, got %d", n)
	}

	// Must NOT use the helper image; uses podman create + podman cp instead.
	var sawCreate, sawCp bool
	for _, c := range fake.calls {
		if c.name != "podman" || len(c.args) == 0 {
			continue
		}
		if c.args[0] == "create" {
			sawCreate = true
		}
		if c.args[0] == "cp" {
			sawCp = true
		}
		if c.containsArg(SeederHelperImage) {
			t.Errorf("scratch bind path must not use helper box: %v", c.args)
		}
	}
	if !sawCreate {
		t.Error("expected `podman create` for scratch bind path")
	}
	if !sawCp {
		t.Error("expected `podman cp` for scratch bind path")
	}
}

func TestProvisionDataEntryDestSubdir(t *testing.T) {
	fake := installFakeRunner(t)
	hostDir := t.TempDir()
	meta := &spec.BoxMetadata{
		Box: "jupyter",
		UID: 1000,
		GID: 1000,
		DataEntries: []spec.LabelDataEntry{
			{
				Volume:  "workspace",
				Staging: "/data/workspace/course/",
				Candy:   "notebook-course",
				Dest:    "course",
			},
		},
	}
	bindMounts := []ResolvedBindMount{{Name: "workspace", HostPath: hostDir}}

	n, err := ProvisionData("podman", "jupyter-img", meta, bindMounts, nil, "jupyter", "", "", DataProvisionInitial)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != 1 {
		t.Errorf("expected 1 seeded, got %d", n)
	}
	runCall := fake.findRunCall()
	if runCall == nil {
		t.Fatal("expected podman run")
	}
	if !runCall.containsSubstring(`mkdir -p "$2"`) || !runCall.containsSubstring("/seed/course") {
		t.Errorf("expected the script to create its destination /seed/course, got args=%v", runCall.args)
	}
	if !runCall.containsSubstring(`cp -a "$1". "$2"/`) || !runCall.containsArg("/data/workspace/course/") || !runCall.containsArg("/seed/course") {
		t.Errorf("expected the copy script over source /data/workspace/course/ and destination /seed/course, got args=%v", runCall.args)
	}

	// Confirm the host subdirectory was created.
	if _, statErr := os.Stat(filepath.Join(hostDir, "course")); statErr != nil {
		t.Errorf("expected host subdir to be created: %v", statErr)
	}
}
