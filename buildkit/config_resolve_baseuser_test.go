package buildkit

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestResolveBox_AdoptsTheBaseUserName pins DESIGN §16.4's contract: `base_user` names the
// account the os adopts, so the resolved box carries the NAME and a home derived from it,
// and the uid and gid 1000, or 0 for root. No box writes an account (D-SCH-7).
func TestResolveBox_AdoptsTheBaseUserName(t *testing.T) {
	for _, c := range []struct {
		name, home string
		id         int
	}{{"fedora", "/home/fedora", 1000}, {"root", "/root", 0}} {
		t.Run(c.name, func(t *testing.T) { adoptsBaseUser(t, c.name, c.home, c.id) })
	}
}

func adoptsBaseUser(t *testing.T, name, home string, id int) {
	t.Helper()
	kinds := map[string]map[string]json.RawMessage{
		"source": {"fedora-image": json.RawMessage(`{"description":"Fedora base image","oci":"quay.io/fedora/fedora:43","os":"fedora"}`)},
		"os":     {"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","base_user":"` + name + `","init":{"container":"supervisord","system":"systemd"}}`)},
	}
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"box": {
				From:    "fedora-image",
				Require: []spec.CandyRef{},
			},
		}),
		PluginKinds: kinds,
	}

	resolved, err := ResolveBox(cfg, "box", "v1", "", ResolveOpts{})
	if err != nil {
		t.Fatalf("ResolveBox() error = %v", err)
	}
	if resolved.User != name {
		t.Errorf("User = %q, want the base_user name %s", resolved.User, name)
	}
	if resolved.Home != home {
		t.Errorf("Home = %q, want %s (derived from the name)", resolved.Home, home)
	}
	if !resolved.UserAdopted {
		t.Error("UserAdopted = false, want true")
	}
	if resolved.UID != id || resolved.GID != id {
		t.Errorf("UID/GID = %d/%d, want %d/%d", resolved.UID, resolved.GID, id, id)
	}
}
