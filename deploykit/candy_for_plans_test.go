package deploykit

import (
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestSelectCandiesForPlans covers the pure plan→candy pick shared (#55 K4) by charly's host
// CandyForPlan and candy/plugin-fleet's plugin-side secret/artifact resolution: CandiesIncluded
// (topo order) then per-plan Candy, deduped in first-seen order, resolved against the supplied map.
// This is the code the collapsed deploy-candy-secrets /
// deploy-artifacts-retrieve seams run host-side -- a regression here misroutes candy secrets.
func TestSelectCandiesForPlans(t *testing.T) {
	candies := map[string]spec.CandyReader{
		"a": testCandy("a", spec.CandyModel{}, spec.CandyView{}),
		"b": testCandy("b", spec.CandyModel{}, spec.CandyView{}),
		"c": testCandy("c", spec.CandyModel{}, spec.CandyView{}),
	}
	plans := []*spec.InstallPlan{
		{CandiesIncluded: []string{"a", "b"}}, // a, b
		nil,                                   // skipped (nil-safe)
		{CandiesIncluded: []string{"b"}, Candy: "c"}, // b dedup, c added
		{Candy: "the-box"},                           // a box's own plan, no candy of the map → skipped
	}

	got, err := SelectCandiesForPlans(plans, candies)
	if err != nil {
		t.Fatalf("SelectCandiesForPlans: %v", err)
	}

	names := make([]string, 0, len(got))
	for _, c := range got {
		names = append(names, c.GetName())
	}
	want := []string{"a", "b", "c"}
	if len(names) != len(want) {
		t.Fatalf("SelectCandiesForPlans returned %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("order[%d] = %q, want %q (full: %v)", i, names[i], want[i], names)
		}
	}
}

// TestSelectCandiesForPlans_Empty pins the empty-input edge: nil plans / nil map → empty, no panic.
func TestSelectCandiesForPlans_Empty(t *testing.T) {
	if got, err := SelectCandiesForPlans(nil, nil); err != nil || len(got) != 0 {
		t.Errorf("SelectCandiesForPlans(nil, nil) = %v, %v; want empty, nil", got, err)
	}
}

// TestSelectCandiesForPlans_MissingAddCandyIsAnError pins plugin-fleet#70's control: a plan whose
// Candy is one of the plan set's add_candies must be in the map; its absence is an error naming it,
// never a silent skip that would drop its secret_require values and artifacts. A plan whose Candy is
// no add_candy (the box's own plan, a baked base layer) is still skipped when absent.
func TestSelectCandiesForPlans_MissingAddCandyIsAnError(t *testing.T) {
	candies := map[string]spec.CandyReader{"a": testCandy("a", spec.CandyModel{}, spec.CandyView{})}
	plans := []*spec.InstallPlan{
		{Box: "vm-adhoc", Candy: "the-box", AddCandies: []string{"k3s-server", "@github.com/opencharly/vm-k3s-server:v2026.278.2001"}},
		{Box: "vm-adhoc", CandiesIncluded: []string{"a"}, Candy: "k3s-server"},
		{Box: "vm-adhoc", Candy: "base-layer"},
	}
	got, err := SelectCandiesForPlans(plans, candies)
	if err == nil || got != nil || !strings.Contains(err.Error(), "k3s-server") {
		t.Fatalf("SelectCandiesForPlans = %v, %v; want nil and an error naming k3s-server", got, err)
	}
	for _, skipped := range []string{"the-box", "base-layer"} {
		if strings.Contains(err.Error(), skipped) {
			t.Errorf("error %q names %q, which is no add_candy and must stay a skip", err, skipped)
		}
	}
}

// TestPlanAddCandyRefs pins the one extra-ref constructor: every plan's AddCandies, deduped in
// first-seen order, scoped to the given box, or to each plan's own Box when box is empty.
func TestPlanAddCandyRefs(t *testing.T) {
	plans := []*spec.InstallPlan{
		{Box: "vm-adhoc", AddCandies: []string{"k3s", "@github.com/opencharly/vm-k3s-server:v2026.278.2001"}},
		nil,
		{Box: "other", AddCandies: []string{"k3s", "plugin-kube"}},
	}
	got := PlanAddCandyRefs(plans, "web")
	refs := make([]string, 0, len(got))
	for _, r := range got {
		refs = append(refs, r.Ref)
		if r.Scope != spec.BoxScope("web") {
			t.Errorf("ref %q scope = %q, want the given box's scope %q", r.Ref, r.Scope, spec.BoxScope("web"))
		}
	}
	if want := "k3s @github.com/opencharly/vm-k3s-server:v2026.278.2001 plugin-kube"; strings.Join(refs, " ") != want {
		t.Fatalf("PlanAddCandyRefs refs = %v, want %q", refs, want)
	}
	// box "": each ref is scoped to its own plan's box, and a candy two boxes both add gets one ref PER
	// box (the dedupe is per scope), so neither box's resolution loses it.
	perBox := PlanAddCandyRefs(plans, "")
	scoped := make([]string, 0, len(perBox))
	for _, r := range perBox {
		scoped = append(scoped, r.Scope+" "+r.Ref)
	}
	if want := strings.Join([]string{
		spec.BoxScope("vm-adhoc") + " k3s",
		spec.BoxScope("vm-adhoc") + " @github.com/opencharly/vm-k3s-server:v2026.278.2001",
		spec.BoxScope("other") + " k3s",
		spec.BoxScope("other") + " plugin-kube",
	}, ", "); strings.Join(scoped, ", ") != want {
		t.Errorf("box \"\": PlanAddCandyRefs = %q, want %q", strings.Join(scoped, ", "), want)
	}
	if got := PlanAddCandyRefs(nil, "web"); len(got) != 0 {
		t.Errorf("PlanAddCandyRefs(nil) = %v, want none", got)
	}
}
