package deploykit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// dirStore is a PullStore whose volume is a second directory, so the executor's use of the store
// is proven without an engine.
type dirStore struct {
	staging, volume string
	commits         int
}

func (s *dirStore) Prepare() error { return engineVolumeStore{staging: s.staging}.Prepare() }

func (s *dirStore) Holds(_ context.Context, rel string) (bool, error) {
	return fileExists(filepath.Join(s.volume, rel))
}

func (s *dirStore) Commit(context.Context) error {
	s.commits++
	if _, err := copyTreeNoClobber(s.staging, s.volume); err != nil {
		return err
	}
	return s.Prepare()
}

// A url row skips what the volume holds without fetching it, and what it does fetch reaches the
// volume; a half-written file left in the staging directory never does.
func TestRunVolumePull_StoreHoldsAndCommits(t *testing.T) {
	staging, volume, src := filepath.Join(t.TempDir(), "staging"), t.TempDir(), t.TempDir()
	for path, body := range map[string]string{
		filepath.Join(src, "new"): "n", filepath.Join(volume, "kept"): "mine", filepath.Join(staging, "half"): "h",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := &dirStore{staging: staging, volume: volume}
	run, err := RunVolumePull(context.Background(), VolumePullRequest{
		VolumeName: "v",
		Entries: []spec.Pull{
			{"url": "file:///nowhere", "to": "kept"},
			{"url": "file://" + filepath.Join(src, "new"), "to": "models/new"},
		},
		Env: PullEnv{VolumeRoot: staging, Store: store, LockRoot: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("RunVolumePull: %v", err)
	}
	if err := run.Wait(context.Background()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	for path, want := range map[string]string{"kept": "mine", "models/new": "n"} {
		if b, err := os.ReadFile(filepath.Join(volume, path)); err != nil || string(b) != want {
			t.Errorf("volume %s = %q, %v; want %q", path, b, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(volume, "half")); err == nil {
		t.Error("a file left in the staging directory reached the volume")
	}
	if store.commits != 2 {
		t.Errorf("commits = %d, want one after each row", store.commits)
	}
}

// The commit script, run by a real shell over two directories, adds what is missing and replaces
// nothing.
func TestCommitScript_NoClobber(t *testing.T) {
	from, seed := t.TempDir(), t.TempDir()
	for path, body := range map[string]string{
		filepath.Join(from, "a b/new file"): "n", filepath.Join(from, "kept"): "staged", filepath.Join(seed, "kept"): "mine",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.ReplaceAll(strings.ReplaceAll(commitScript, "/seed", seed), "/from", from)
	if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("commit script: %v\n%s", err, out)
	}
	for path, want := range map[string]string{"a b/new file": "n", "kept": "mine"} {
		if b, err := os.ReadFile(filepath.Join(seed, path)); err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q", path, b, err, want)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(seed, "*", "*.charly-pull")); len(left) != 0 {
		t.Errorf("temporary names left: %q", left)
	}
}
