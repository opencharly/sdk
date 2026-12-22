package buildkit

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/opencharly/spec/spec"
)

// ubuntuKinds is a project whose os ships an account that a box adopts.
func ubuntuKinds() map[string]map[string]json.RawMessage {
	return map[string]map[string]json.RawMessage{
		"source": {"ubuntu-image": json.RawMessage(`{"description":"Ubuntu base image","oci":"docker.io/library/ubuntu:26.04","os":"ubuntu"}`)},
		"os":     {"ubuntu": json.RawMessage(`{"description":"Ubuntu 26.04","family":"ubuntu","version":"26.04","package_manager":"apt","base_user":"ubuntu","init":{"container":"supervisord","system":"systemd"}}`)},
	}
}

// A box shares its platform and its tag with the boxes that start from it; the nearest box that writes
// a value wins (DESIGN D-DEF-2). The os at the end of the chain decides the account (D-SCH-7).
func TestResolveBox_TakesTheFieldsOfTheBoxItStartsFrom(t *testing.T) {
	amd64 := []string{"linux/amd64"}
	both := []string{"linux/amd64", "linux/arm64"}
	shared := &spec.Config{
		Box:         boxMapOf(map[string]spec.BoxConfig{"far": {From: "ubuntu-image", Platforms: amd64}}),
		PluginKinds: ubuntuKinds(),
	}
	kinds := ubuntuKinds()
	kinds["source"]["fedora-image"] = json.RawMessage(`{"description":"Fedora base image","oci":"quay.io/fedora/fedora:43","os":"fedora"}`)
	kinds["os"]["fedora"] = json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","init":{"container":"supervisord","system":"systemd"}}`)
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"base":       {From: "ubuntu-image", Platforms: amd64, Tag: "v9"},
			"plain":      {From: "base"},
			"grandchild": {From: "plain"},
			"own":        {From: "base", Platforms: both, Tag: "auto"},
			"imported":   {From: "shared.far"},
			"no-account": {From: "fedora-image"},
			"on-that":    {From: "no-account"},
		}),
		PluginKinds: kinds,
		Namespaces:  map[string]*spec.Config{"shared": shared},
	}
	cases := []struct {
		box       string
		user      string
		adopted   bool
		platforms []string
		tag       string
	}{
		{"base", "ubuntu", true, amd64, "v9"},
		{"plain", "ubuntu", true, amd64, "v9"},
		{"grandchild", "ubuntu", true, amd64, "v9"},
		{"own", "ubuntu", true, both, "calver"},
		{"imported", "ubuntu", true, amd64, "calver"},
		{"no-account", "user", false, both, "calver"},
		{"on-that", "user", false, both, "calver"},
	}
	for _, c := range cases {
		got, err := ResolveBox(cfg, c.box, "calver", "", ResolveOpts{})
		if err != nil {
			t.Errorf("ResolveBox(%s): %v", c.box, err)
			continue
		}
		if got.User != c.user || got.UID != 1000 || got.GID != 1000 || got.UserAdopted != c.adopted || got.Home != "/home/"+c.user {
			t.Errorf("%s: account %s %d:%d adopted=%v in %s, want %s 1000:1000 adopted=%v",
				c.box, got.User, got.UID, got.GID, got.UserAdopted, got.Home, c.user, c.adopted)
		}
		if !slices.Equal(got.Platforms, c.platforms) || got.Tag != c.tag {
			t.Errorf("%s: platforms %v tag %s, want %v %s", c.box, got.Platforms, got.Tag, c.platforms, c.tag)
		}
	}
}
