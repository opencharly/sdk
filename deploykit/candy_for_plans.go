package deploykit

import (
	"fmt"
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
)

// candy_for_plans.go — the pure plan→candy SELECTION shared (R3) by the plugin-side secret/artifact
// resolvers — candy/plugin-fleet's secret/artifact resolution AND candy/plugin-deploy-pod's overlay
// buildOverlay — and the ONE constructor for the extra candy refs a plan set needs in the envelope it
// is resolved against (PlanAddCandyRefs). Both pair the selection with the candy set already held in
// the resolved-project envelope (dg.Candies) — no host scan.

// PlanAddCandyRefs is the extra candy refs a plan set needs in a resolved-project envelope: every
// plan's AddCandies (the compile stamps the ORIGINAL authored ref there, so a REMOTE add_candy outside
// the project closure is reachable), deduped per scope in first-seen order, each scoped to the box it
// is part of via spec.ScopedExtraCandyRefs: a candy two boxes both add yields one ref per box, so neither
// box's resolution loses it. box names that box; an empty box scopes each ref to its own
// plan's Box. A plan set's secret, artifact and overlay resolution must fetch its envelope with
// these refs, or a remote add_candy is simply absent from it.
func PlanAddCandyRefs(plans []*spec.InstallPlan, box string) []spec.ExtraCandyRef {
	type scoped struct{ scope, ref string }
	seen := map[scoped]bool{}
	var out []spec.ExtraCandyRef
	for _, p := range plans {
		if p == nil {
			continue
		}
		scope := box
		if scope == "" {
			scope = p.Box
		}
		for _, n := range p.AddCandies {
			k := scoped{scope, n}
			if n == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, spec.ScopedExtraCandyRefs(spec.BoxScope(scope), n)...)
		}
	}
	return out
}

// SelectCandiesForPlans returns the candies backing plans — each plan's CandiesIncluded (topo order)
// then its own Candy — deduped, in first-seen order, resolved against the supplied candies map. Pure:
// no scan, no I/O — the candies map is whatever the caller already resolved (an envelope's
// CandyModels). A name the map does not hold is skipped — a plan set legitimately carries plans whose
// Candy is no candy of the map (the box's own plan, named after the box; an already-baked base
// layer) — EXCEPT a plan whose Candy is one of the plan set's add_candies: that candy is one the
// deploy asked for, so its absence is an ERROR naming it, never a silent skip that drops its
// secret_require values and artifacts (opencharly/plugin-fleet#70: a remote add_candy the envelope
// was fetched without).
func SelectCandiesForPlans(plans []*spec.InstallPlan, candies map[string]spec.CandyReader) ([]spec.CandyReader, error) {
	asked := map[string]bool{}
	for _, p := range plans {
		if p == nil {
			continue
		}
		for _, n := range p.AddCandies {
			asked[n] = true
		}
	}
	seen := map[string]bool{}
	var ordered []spec.CandyReader
	var missing []string
	pick := func(name string, mustExist bool) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		if l, ok := candies[name]; ok {
			ordered = append(ordered, l)
			return
		}
		if mustExist {
			missing = append(missing, name)
		}
	}
	for _, p := range plans {
		if p == nil {
			continue
		}
		for _, name := range p.CandiesIncluded {
			pick(name, false)
		}
		pick(p.Candy, asked[p.Candy])
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("the deploy's add_candy candies are not in the resolved project: %s (fetch the envelope with the plans' add_candy refs, deploykit.PlanAddCandyRefs)", strings.Join(missing, ", "))
	}
	return ordered, nil
}
