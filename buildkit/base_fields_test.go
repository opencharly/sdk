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

// A box shares its platform, its tag and its account with the boxes that start from it (DESIGN
// D-DEF-2). The nearest box that writes a value wins. The account is one value: its name, uid, gid
// and policy come from one box, so no box runs one account's name with another account's uid.
func TestResolveBox_TakesTheFieldsOfTheBoxItStartsFrom(t *testing.T) {
	id := func(n int) *int { return &n }
	amd64 := []string{"linux/amd64"}
	both := []string{"linux/amd64", "linux/arm64"}
	shared := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"far": {From: "ubuntu-image", User: "far", Platforms: amd64},
		}),
		PluginKinds: ubuntuKinds(),
	}
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"base":       {From: "ubuntu-image", User: "app", UID: id(1234), GID: id(1235), Platforms: amd64, Tag: "v9"},
			"plain":      {From: "base"},
			"grandchild": {From: "plain"},
			"own":        {From: "base", User: "dev", Platforms: both, Tag: "auto"},
			"same-user":  {From: "plain", User: "app"},
			"own-uid":    {From: "base", UID: id(2000)},
			"adopting":   {From: "base", UserPolicy: "adopt"},
			"created":    {From: "ubuntu-image", UserPolicy: "create"},
			"on-created": {From: "created"},
			"silent":     {From: "ubuntu-image"},
			"on-silent":  {From: "silent"},
			"imported":   {From: "shared.far"},
		}),
		PluginKinds: ubuntuKinds(),
		Namespaces:  map[string]*spec.Config{"shared": shared},
	}
	cases := []struct {
		box       string
		user      string
		uid, gid  int
		adopted   bool
		platforms []string
		tag       string
	}{
		{"base", "app", 1234, 1235, false, amd64, "v9"},
		{"plain", "app", 1234, 1235, false, amd64, "v9"},
		{"grandchild", "app", 1234, 1235, false, amd64, "v9"},
		{"own", "dev", 1000, 1000, false, both, "calver"},
		{"same-user", "app", 1234, 1235, false, amd64, "v9"},
		{"own-uid", "ubuntu", 2000, 1000, true, amd64, "v9"},
		{"adopting", "ubuntu", 1000, 1000, true, amd64, "v9"},
		{"on-created", "user", 1000, 1000, false, both, "calver"},
		{"on-silent", "ubuntu", 1000, 1000, true, both, "calver"},
		{"imported", "far", 1000, 1000, false, amd64, "calver"},
	}
	for _, c := range cases {
		got, err := ResolveBox(cfg, c.box, "calver", "", ResolveOpts{})
		if err != nil {
			t.Errorf("ResolveBox(%s): %v", c.box, err)
			continue
		}
		if got.User != c.user || got.UID != c.uid || got.GID != c.gid || got.UserAdopted != c.adopted {
			t.Errorf("%s: account %s %d:%d adopted=%v, want %s %d:%d adopted=%v",
				c.box, got.User, got.UID, got.GID, got.UserAdopted, c.user, c.uid, c.gid, c.adopted)
		}
		if got.Home != "/home/"+c.user {
			t.Errorf("%s: home %s, want /home/%s", c.box, got.Home, c.user)
		}
		if !slices.Equal(got.Platforms, c.platforms) || got.Tag != c.tag {
			t.Errorf("%s: platforms %v tag %s, want %v %s", c.box, got.Platforms, got.Tag, c.platforms, c.tag)
		}
	}
}
