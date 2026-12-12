package deploykit

import (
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
		`cp -an /etc/yum.repos.d/. "/seed"/`,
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
	if !strings.Contains(argv, `cp -a /data/w/. "/seed/sub"/`) || !strings.Contains(argv, "-v charly-x-w:/seed") {
		t.Errorf("staging entry argv = %q, want its mount source and `cp -a /data/w/. \"/seed/sub\"/`", argv)
	}
}
