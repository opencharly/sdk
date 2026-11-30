package deploykit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestVolumeNameBelongsTo is the regression guard for the volume-teardown /
// listing over-match: a base deploy's volume prefix (charly-<base>-) is itself a
// prefix of every sibling instance's volume name (charly-<base>-<instance>-<vol>),
// and podman's `volume ls --filter name=` is a SUBSTRING match. Without the
// sibling exclusion, `charly remove --purge <base>` (and `charly volume list
// <base>`) would touch a live instance's volumes — silent data loss. The test
// pins the exact names observed in the field.
func TestVolumeNameBelongsTo(t *testing.T) {
	// The field reproduction: base deploy `githubrunner` with instances no-1..no-4.
	dc := &DeployConfig{Deploy: map[string]DeployNode{
		"githubrunner":       {},
		"githubrunner/no-1":  {},
		"githubrunner/no-2":  {},
		"githubrunner/no-3":  {},
		"githubrunner/no-4":  {},
		"unrelated":          {},
		"unrelated/tenant-a": {},
	}}
	baseSiblings := SiblingVolumePrefixes(dc, "githubrunner", "")

	tests := []struct {
		name     string
		vol      string
		box      string
		instance string
		want     bool
	}{
		{"base owns its own state", "charly-githubrunner-state", "githubrunner", "", true},
		{"base owns its own storage", "charly-githubrunner-storage", "githubrunner", "", true},
		{"base must NOT claim instance no-1 state", "charly-githubrunner-no-1-state", "githubrunner", "", false},
		{"base must NOT claim instance no-4 storage", "charly-githubrunner-no-4-storage", "githubrunner", "", false},
		{"instance no-2 owns its own state", "charly-githubrunner-no-2-state", "githubrunner", "no-2", true},
		{"instance no-2 must NOT claim no-2x (dash-anchored)", "charly-githubrunner-no-2x-state", "githubrunner", "no-2", false},
		{"instance no-2 must NOT claim a sibling no-3", "charly-githubrunner-no-3-state", "githubrunner", "no-2", false},
		{"base must NOT claim an unrelated volume", "charly-other-state", "githubrunner", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sib := baseSiblings
			if tc.instance != "" {
				sib = SiblingVolumePrefixes(dc, tc.box, tc.instance)
			}
			if got := VolumeNameBelongsTo(tc.vol, tc.box, tc.instance, sib); got != tc.want {
				t.Errorf("VolumeNameBelongsTo(%q, %q, %q) = %v, want %v", tc.vol, tc.box, tc.instance, got, tc.want)
			}
		})
	}
}

// TestSiblingVolumePrefixes_ExcludesSelf pins the self-exclusion: the returned
// set never contains the queried deploy's own prefix, so a caller can hand it
// straight to VolumeNameBelongsTo without filtering.
func TestSiblingVolumePrefixes_ExcludesSelf(t *testing.T) {
	dc := &DeployConfig{Deploy: map[string]DeployNode{
		"app":      {},
		"app/work": {},
		"app/dev":  {},
	}}
	self := DeployVolumePrefix("app", "")
	for _, p := range SiblingVolumePrefixes(dc, "app", "") {
		if p == self {
			t.Fatalf("SiblingVolumePrefixes included the queried deploy's own prefix %q", self)
		}
	}
	// Nil config (the orphaned-deploy case) yields no siblings — the caller falls
	// back to the bare prefix, matching the pre-existing best-effort contract.
	if got := SiblingVolumePrefixes(nil, "app", ""); got != nil {
		t.Errorf("SiblingVolumePrefixes(nil, ...) = %v, want nil", got)
	}
}

// TestVolumeNameBelongsTo_SharedNeverOwned: a shared store is box-wide, so no deployment may
// claim it for teardown or listing. The colliding-key case is the guard's real branch: a deploy
// named `shared` has prefix `charly-shared-`, which DOES match a shared store's name without the
// guard.
func TestVolumeNameBelongsTo_SharedNeverOwned(t *testing.T) {
	if VolumeNameBelongsTo(SharedVolumeName("app", "models"), "app", "", nil) {
		t.Fatal("a shared volume must never belong to a deployment")
	}
	if VolumeNameBelongsTo(SharedVolumeName("app", "models"), "shared", "", nil) {
		t.Fatal("a shared volume must never belong to a deployment whose prefix collides with the reserved namespace")
	}
	if !VolumeNameBelongsTo("charly-app-data", "app", "", nil) {
		t.Fatal("an exclusive base-deploy volume must belong to it")
	}
}

// TestScopeVolumesToDeployKey_LeavesShared: an instance rescope moves the exclusive label
// volume to the deploy prefix and leaves the shared one at its box identity.
func TestScopeVolumesToDeployKey_LeavesShared(t *testing.T) {
	meta := &spec.BoxMetadata{Box: "app", Volume: []spec.VolumeMount{
		{VolumeName: "charly-app-models", ContainerPath: "/models", Sharing: "shared"},
		{VolumeName: "charly-app-data", ContainerPath: "/data"},
	}}
	ScopeVolumesToDeployKey(meta, "app", "one")
	if got := meta.Volume[0].VolumeName; got != "charly-app-models" {
		t.Errorf("shared volume was rescoped to %q", got)
	}
	if got := meta.Volume[1].VolumeName; got != "charly-app-one-data" {
		t.Errorf("exclusive volume = %q, want charly-app-one-data", got)
	}
}
