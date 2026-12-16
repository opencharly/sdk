package deploykit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// A staging entry of the label's data keeps its own command: the shared function takes the entry's
// staging path and destination subdirectory.
func TestProvisionFromRunnableImage_StagingEntryKeepsItsCommand(t *testing.T) {
	fake := &fakeRunner{}
	orig := dataCmdRun
	dataCmdRun = fake.run
	t.Cleanup(func() { dataCmdRun = orig })

	if err := provisionFromRunnableImage("podman", "example.invalid/img:1", &spec.BoxMetadata{UID: 1000, GID: 1000},
		spec.LabelDataEntry{Volume: "w", Staging: "/data/w/", Dest: "sub", Candy: "c"},
		seedTarget{bareName: "w", mountSource: "charly-x-w"}, DataProvisionInitial); err != nil {
		t.Fatalf("provisionFromRunnableImage: %v", err)
	}
	argv := strings.Join(append([]string{fake.calls[0].name}, fake.calls[0].args...), " ")
	if !strings.Contains(argv, `mkdir -p "$2" && cp -a "$1". "$2"/ 2>&1 sh /data/w/ /seed/sub`) || !strings.Contains(argv, "-v charly-x-w:/seed") {
		t.Errorf("staging entry argv = %q, want its mount source, the copy script and the paths `/data/w/ /seed/sub`", argv)
	}
	if strings.Contains(argv, "exit 0") {
		t.Errorf("a staging entry's missing path must stay an error, but its script tolerates it: %q", argv)
	}
}

// The merge script itself runs under a real POSIX shell: a source the image carries is copied
// without overwriting, a source it does not carry copies nothing and succeeds for an optional
// copy, and the same missing source is the error of a required copy. A path with shell
// metacharacters is data.
func TestCopyScript_RunsUnderPosixShell(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src dir; $(touch pwned)")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "from-box"), []byte("box"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(script, from, to string) error {
		return exec.Command("sh", "-c", script, "sh", from, to).Run()
	}

	dest := filepath.Join(root, "dest")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "from-box"), []byte("operator"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(mergeCopyScript("cp -a", true), src+"/", dest); err != nil {
		t.Fatalf("copy of a present source: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "from-box")); string(b) != "operator" {
		t.Errorf("a no-clobber copy overwrote the operator's file: %q", b)
	}
	if _, err := os.Stat(filepath.Join(root, "pwned")); err == nil {
		t.Error("a metacharacter in the source path ran as a command")
	}

	empty := filepath.Join(root, "empty")
	if err := run(mergeCopyScript("cp -a", true), filepath.Join(root, "absent")+"/", empty); err != nil {
		t.Errorf("an optional copy of an absent source: %v, want nil", err)
	}
	if err := run(copyScript("cp -a", false), filepath.Join(root, "absent")+"/", empty); err == nil {
		t.Error("a required copy of an absent source succeeded, want its error")
	}
}

// TestMergeCopyScript_RunsUnderPosixShell: the merge script adds every entry the destination
// lacks at every depth — a new file, a new nested file, a dotted name, a symlink — and keeps
// every entry already there (D-VOL-4).
func TestMergeCopyScript_RunsUnderPosixShell(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(src, "c.txt"), "new")
	write(filepath.Join(src, "a", "b.txt"), "new-b")
	write(filepath.Join(src, "a", "new.txt"), "new-a")
	write(filepath.Join(src, "a", "sub", "new2.txt"), "new2")
	write(filepath.Join(src, ".dotfile"), "dot")
	write(filepath.Join(src, ".hidden", "h.txt"), "hidden")
	write(filepath.Join(dst, "keep.txt"), "keep")
	write(filepath.Join(dst, "a", "b.txt"), "old")
	if err := os.Symlink("c.txt", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("sh", "-c", mergeCopyScript("cp -a", false), "sh", src+"/", dst).Run(); err != nil {
		t.Fatalf("merge copy: %v", err)
	}
	for path, want := range map[string]string{
		"keep.txt": "keep", "a/b.txt": "old", "c.txt": "new", "a/new.txt": "new-a",
		"a/sub/new2.txt": "new2", ".dotfile": "dot", ".hidden/h.txt": "hidden",
	} {
		if b, err := os.ReadFile(filepath.Join(dst, path)); err != nil || string(b) != want {
			t.Errorf("%s = %q (%v), want %q", path, b, err, want)
		}
	}
	if target, err := os.Readlink(filepath.Join(dst, "link")); err != nil || target != "c.txt" {
		t.Errorf("link -> %q (%v), want the copied symlink to c.txt", target, err)
	}
	if err := exec.Command("sh", "-c", mergeCopyScript("cp -a", true), "sh", filepath.Join(root, "absent")+"/", filepath.Join(root, "out")).Run(); err != nil {
		t.Errorf("an optional merge of an absent source: %v, want nil", err)
	}
}
