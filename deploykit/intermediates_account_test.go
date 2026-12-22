package deploykit

import (
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// An intermediate runs as the account its consumers share, and two accounts never share one, also
// when both have the same uid: the hoisted candies write to the home of the box they came from.
func TestComputeIntermediates_RunAsTheirConsumersAccount(t *testing.T) {
	candies := map[string]CandyModel{}
	for _, name := range []string{"share", "one", "two"} {
		candies[name] = candyFixture(spec.CandyModel{Name: name}, spec.CandyView{})
	}
	box := func(name, user string, uid, gid int, adopted bool, own string) *buildkit.ResolvedBox {
		return &buildkit.ResolvedBox{ResolvedBox: spec.ResolvedBox{
			Name: name, Base: "ext:1", IsExternalBase: true, Candy: []string{"share", own},
			User: user, UID: uid, GID: gid, UserAdopted: adopted, Home: "/homes/" + user,
			BuildFormats: []string{"rpm"},
		}}
	}
	boxes := map[string]*buildkit.ResolvedBox{
		"app-one": box("app-one", "app", 1234, 1235, false, "one"),
		"app-two": box("app-two", "app", 1234, 1235, false, "two"),
		"dev-one": box("dev-one", "dev", 1234, 1235, true, "one"),
		"dev-two": box("dev-two", "dev", 1234, 1235, true, "two"),
	}
	result, err := ComputeIntermediates(boxes, candies, "r", "v1")
	if err != nil {
		t.Fatal(err)
	}
	for name, own := range boxes {
		base := result[result[name].Base]
		if base == nil || !base.Auto {
			t.Errorf("%s starts from %q, not from a shared intermediate", name, result[name].Base)
			continue
		}
		if base.User != own.User || base.UID != own.UID || base.GID != own.GID || base.Home != own.Home || base.UserAdopted != own.UserAdopted {
			t.Errorf("%s runs as %s %d:%d in %s, its intermediate %s as %s %d:%d in %s",
				name, own.User, own.UID, own.GID, own.Home, base.Name, base.User, base.UID, base.GID, base.Home)
		}
	}
}
