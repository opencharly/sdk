package deploykit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"
)

// fillEngine records the engine calls of a fill; listed is what the volume holds, and failCopy
// makes the next copy fail the way a killed container does.
type fillEngine struct {
	calls    []string
	listed   string
	failCopy bool
}

func (f *fillEngine) install(t *testing.T) {
	t.Helper()
	run, out := dataCmdRun, dataCmdOutput
	dataCmdRun = func(_ string, args ...string) error {
		argv := strings.Join(args, " ")
		f.calls = append(f.calls, argv)
		if f.failCopy && strings.Contains(argv, "cp -a") {
			f.failCopy = false
			return errors.New("exit status 137")
		}
		return nil
	}
	dataCmdOutput = func(_ string, args ...string) ([]byte, error) {
		f.calls = append(f.calls, strings.Join(args, " "))
		return []byte(f.listed), nil
	}
	t.Cleanup(func() { dataCmdRun, dataCmdOutput = run, out })
}

func boxFill(lockRoot string) VolumeFill {
	return VolumeFill{Engine: "podman", ImageRef: "example.invalid/box:1", Meta: &spec.BoxMetadata{UID: 1000, GID: 1000},
		Volume: "charly-web-data", Dest: "/srv/data", LockRoot: lockRoot, BoxPath: "/var/lib/app"}
}

func marked(t *testing.T, lockRoot string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(lockRoot, "volume", "charly-web-data.filling"))
	return err == nil
}

func TestFillVolume_BoxContentIntoAnEmptyVolume(t *testing.T) {
	f, root := &fillEngine{}, t.TempDir()
	f.install(t)
	if err := FillVolume(boxFill(root)); err != nil {
		t.Fatalf("FillVolume: %v", err)
	}
	if len(f.calls) != 2 || !strings.HasSuffix(f.calls[0], "example.invalid/box:1 ls -A /seed") {
		t.Fatalf("calls = %q, want the listing and the copy", f.calls)
	}
	for _, want := range []string{"-v /srv/data:/seed", "--userns=keep-id:uid=1000,gid=1000", `cp -a "$p" "$2/$p" 2>&1 || exit 1; fi; done sh /var/lib/app/ /seed`} {
		if !strings.Contains(f.calls[1], want) {
			t.Errorf("copy %q lacks %q", f.calls[1], want)
		}
	}
	if strings.Contains(f.calls[1], "--user 0") {
		t.Errorf("a box's content is copied as the image user: %q", f.calls[1])
	}
	if marked(t, root) {
		t.Error("the marker outlived a finished fill")
	}
}

func TestFillVolume_LeavesAVolumeThatHoldsFiles(t *testing.T) {
	f, root := &fillEngine{listed: "operator.db\n"}, t.TempDir()
	f.install(t)
	if err := FillVolume(boxFill(root)); err != nil {
		t.Fatalf("FillVolume: %v", err)
	}
	if len(f.calls) != 1 || marked(t, root) {
		t.Fatalf("calls = %q marked=%v, want the listing alone", f.calls, marked(t, root))
	}
}

func TestFillVolume_AnUnfinishedFillIsEmptiedAndRepeated(t *testing.T) {
	f, root := &fillEngine{failCopy: true}, t.TempDir()
	f.install(t)
	if err := FillVolume(boxFill(root)); err == nil {
		t.Fatal("a failed copy succeeded")
	}
	if !marked(t, root) {
		t.Fatal("a failed copy left no marker")
	}
	// The next realization finds a partial volume.
	f.calls, f.listed = nil, "partial\n"
	if err := FillVolume(boxFill(root)); err != nil {
		t.Fatalf("FillVolume again: %v", err)
	}
	if len(f.calls) != 2 || !strings.HasSuffix(f.calls[0], "find /seed -mindepth 1 -delete") || !strings.Contains(f.calls[1], "find . -mindepth 1") {
		t.Fatalf("calls = %q, want the emptying and the copy", f.calls)
	}
	if marked(t, root) {
		t.Error("the marker outlived a finished fill")
	}
}

func TestFillVolume_ClonesAnotherVolumeReadOnlyAsRoot(t *testing.T) {
	f, root := &fillEngine{}, t.TempDir()
	f.install(t)
	req := boxFill(root)
	req.BoxPath, req.SourceVolume = "", "charly-models"
	if err := FillVolume(req); err != nil {
		t.Fatalf("FillVolume: %v", err)
	}
	if len(f.calls) != 3 || f.calls[0] != "volume inspect --format {{.Name}} charly-models" {
		t.Fatalf("calls = %q, want the source check, the listing and the copy", f.calls)
	}
	for _, want := range []string{"--user 0", "-v charly-models:/from:ro", "-v /srv/data:/seed", "cp -a /from/. /seed/"} {
		if !strings.Contains(f.calls[2], want) {
			t.Errorf("clone %q lacks %q", f.calls[2], want)
		}
	}
}

func TestFillVolume_RefusesWhatItCannotFill(t *testing.T) {
	f, root := &fillEngine{}, t.TempDir()
	f.install(t)
	absent := boxFill(root)
	absent.BoxPath, absent.SourceVolume = "", filepath.Join(root, "never-made")
	both, neither := boxFill(root), boxFill(root)
	both.SourceVolume = "charly-models"
	neither.BoxPath = ""
	for name, req := range map[string]VolumeFill{"an absent source": absent, "two sources": both, "no source": neither} {
		if err := FillVolume(req); err == nil {
			t.Errorf("%s: filled, want a refusal", name)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("a refused fill ran the engine: %q", f.calls)
	}
}

// holdFillLock takes the volume's node lock the way a running fill holds it, and returns its
// release.
func holdFillLock(t *testing.T, root string) func() {
	t.Helper()
	path := filepath.Join(root, "volume", kit.SanitizeDeployName("charly-web-data")+".lock")
	release, err := lock.AcquireFileLock(path, false)
	if err != nil {
		t.Fatalf("holding the node lock: %v", err)
	}
	return func() { _ = release() }
}

// TestFillVolume_NothingToSeedDoesNotWaitOnTheNodeLock: a volume that already holds content has
// nothing to seed, so FillVolume does not wait on the node lock a running fill holds (D-VOL-4).
func TestFillVolume_NothingToSeedDoesNotWaitOnTheNodeLock(t *testing.T) {
	f, root := &fillEngine{listed: "operator.db\n"}, t.TempDir()
	f.install(t)
	release := holdFillLock(t, root)
	defer release()
	done := make(chan error, 1)
	go func() { done <- FillVolume(boxFill(root)) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("FillVolume: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("FillVolume waited on the node lock with nothing to seed")
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls = %q, want the listing alone", f.calls)
	}
}

// TestFillVolume_SeedThatIsNeededStillWaitsForTheNodeLock: an empty volume is seeded, so the fill
// waits for the node lock the running fill holds and copies only after it is released (D-VOL-4).
func TestFillVolume_SeedThatIsNeededStillWaitsForTheNodeLock(t *testing.T) {
	f, root := &fillEngine{}, t.TempDir()
	f.install(t)
	release := holdFillLock(t, root)
	done := make(chan error, 1)
	go func() { done <- FillVolume(boxFill(root)) }()
	select {
	case err := <-done:
		t.Fatalf("FillVolume ran while another fill held the node lock (err %v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("FillVolume: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("FillVolume never ran after the node lock was released")
	}
	if len(f.calls) == 0 || !strings.Contains(f.calls[len(f.calls)-1], "find . -mindepth 1") {
		t.Fatalf("calls = %q, want the copy after the wait", f.calls)
	}
}
