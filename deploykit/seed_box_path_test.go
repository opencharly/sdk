package deploykit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// SeedBoxPath fills a host directory from a box's own path: one container of the box image under
// the pod's keep-id mapping runs a no-clobber copy of the path into the mounted directory.
func TestSeedBoxPath_CopiesTheGuestPathIntoTheSource(t *testing.T) {
	fake := &fakeRunner{}
	orig := dataCmdRun
	dataCmdRun = fake.run
	t.Cleanup(func() { dataCmdRun = orig })

	meta := &spec.BoxMetadata{UID: 1000, GID: 1000}
	if err := SeedBoxPath("podman", "example.invalid/box:1", meta, "/etc/yum.repos.d", "/srv/vault"); err != nil {
		t.Fatalf("SeedBoxPath: %v", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %d, want one container run", len(fake.calls))
	}
	argv := strings.Join(append([]string{fake.calls[0].name}, fake.calls[0].args...), " ")
	for _, want := range []string{
		"run --rm -v /srv/vault:/seed",
		"--userns=keep-id:uid=1000,gid=1000",
		"example.invalid/box:1 sh -c",
		`[ -d "$1" ] || exit 0; mkdir -p "$2" && cp -an "$1". "$2"/ 2>&1 sh /etc/yum.repos.d/ /seed`,
	} {
		if !strings.Contains(argv, want) {
			t.Errorf("argv %q lacks %q", argv, want)
		}
	}
}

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

// The script itself runs under a real POSIX shell: a source the image carries is copied without
// overwriting, a source it does not carry copies nothing and succeeds for an optional copy, and the
// same missing source is the error of a required copy. A path with shell metacharacters is data.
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
	if err := run(copyScript("cp -an", true), src+"/", dest); err != nil {
		t.Fatalf("copy of a present source: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "from-box")); string(b) != "operator" {
		t.Errorf("a no-clobber copy overwrote the operator's file: %q", b)
	}
	if _, err := os.Stat(filepath.Join(root, "pwned")); err == nil {
		t.Error("a metacharacter in the source path ran as a command")
	}

	empty := filepath.Join(root, "empty")
	if err := run(copyScript("cp -an", true), filepath.Join(root, "absent")+"/", empty); err != nil {
		t.Errorf("an optional copy of an absent source: %v, want nil", err)
	}
	if err := run(copyScript("cp -a", false), filepath.Join(root, "absent")+"/", empty); err == nil {
		t.Error("a required copy of an absent source succeeded, want its error")
	}
}
