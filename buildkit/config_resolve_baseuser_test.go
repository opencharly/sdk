package buildkit

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestResolveBox_AdoptsTheBaseUserName pins DESIGN §16.4's contract: `base_user` names the
// account the os adopts, so the resolved box carries the NAME and a home derived from it,
// while the uid and gid stay the image's facts (the box config's values, which this box
// takes from the image config and never from the authored side).
func TestResolveBox_AdoptsTheBaseUserName(t *testing.T) {
	kinds := map[string]map[string]json.RawMessage{
		"source": {"fedora-image": json.RawMessage(`{"description":"Fedora base image","oci":"quay.io/fedora/fedora:43","os":"fedora"}`)},
		"os":     {"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","base_user":"fedora","init":{"container":"supervisord","system":"systemd"}}`)},
	}
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"box": {
				From:       "fedora-image",
				Require:    []spec.CandyRef{},
				UserPolicy: "adopt",
			},
		}),
		PluginKinds: kinds,
	}

	resolved, err := ResolveBox(cfg, "box", "v1", "", ResolveOpts{})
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
