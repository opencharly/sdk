package buildkit

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestResolveBox_AdoptsTheBaseUserName pins DESIGN §16.4's contract: `base_user` names the
// account the os adopts, so the resolved box carries the NAME and a home derived from it,
// while the uid and gid stay the image's facts (the box config's values, which this box
// takes from the image config and never from the authored side).
func TestResolveBox_AdoptsTheBaseUserName(t *testing.T) {
	name := spec.Name("fedora")
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"box": {
				Base:       "quay.io/fedora/fedora:43",
				Build:      []string{"rpm"},
				Distro:     []string{"fedora"},
				Require:    []spec.CandyRef{},
				UserPolicy: "adopt",
			},
		}),
	}
	opts := ResolveOpts{DistroCfg: &spec.DistroConfig{
		Distro: map[string]*spec.ResolvedDistro{"fedora": {BaseUser: &name}},
	}}

	resolved, err := ResolveBox(cfg, "box", "v1", "", opts)
	if err != nil {
		t.Fatalf("ResolveBox() error = %v", err)
	}
	if resolved.User != "fedora" {
		t.Errorf("User = %q, want the base_user name fedora", resolved.User)
	}
	if resolved.Home != "/home/fedora" {
		t.Errorf("Home = %q, want /home/fedora (derived from the name)", resolved.Home)
	}
	if !resolved.UserAdopted {
		t.Error("UserAdopted = false, want true")
	}
	if resolved.UID != 1000 || resolved.GID != 1000 {
		t.Errorf("UID/GID = %d/%d, want the image facts 1000/1000, not an authored number", resolved.UID, resolved.GID)
	}
}
