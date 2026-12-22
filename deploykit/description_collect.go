package deploykit

import (
	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// description_collect.go — collect the baked `step:` view for the ai.opencharly.description
// OCI label (FLOOR-SLIM Unit 4, moved from charly/description_collect.go). Its callers
// (render_baked_metadata.go's OCI-label bake, check_cmd.go's CLI-free live-check gather
// engine) import deploykit freely, so deploykit.CollectDescriptions is a normal
// same-pattern kit-consumption call needing no new seam. BoxCandyChain
// (config_candy_chain.go) already lives here (fs-deploy's FLOOR-SLIM Unit-1 landing).
//
// CollectDescriptions walks the base-box chain for boxName and gathers every kind: entity's
// step: into a three-section LabelDescriptionSet. The walk mirrors CollectHooks and
// CollectShell: candy-order per level, then step into internal base, dedupe by candy name,
// stop at first external base OR on cycle.
//
// Bake rule (what goes IN the label): the VERIFICATION view of step: — every check: and
// harness_check: step. run: and harness_run: steps are not baked (D-CANDY-9: a label carries
// checks only), and neither is the install timeline — it is consumed by the
// InstallPlan→Containerfile/DeployExecutor and is already materialized in the image.
//
// MergeDeployDescriptions (the per-host deploy-plan overlay onto a baked LabelDescriptionSet)
// lives in sdk/kit (description_merge.go) — pure over LabelDescriptionSet/spec.Step, zero core
// state. Its sole caller, the "live" gather engine's pod path, is plugin-side too
// (candy/plugin-check/live_gather.go's pluginCheckLivePod) and calls kit.MergeDeployDescriptions
// directly.

// BakeableSteps returns the subset of a plan that belongs in the runtime descriptor label per
// the bake rule above.
func BakeableSteps(plan []spec.Step) []spec.Step {
	var out []spec.Step
	for _, s := range plan {
		if s.Check == "" && s.HarnessCheck == "" {
			continue // D-CANDY-9: a label step is a check
		}
		out = append(out, s)
	}
	return out
}

// CollectDescriptions returns nil if every section is empty.
func CollectDescriptions(cfg *spec.Config, layers map[string]spec.CandyReader, boxName string, img *ResolvedBox) *spec.LabelDescriptionSet {
	set := &spec.LabelDescriptionSet{}

	// What the box writes itself is the box's section below, not a candy's.
	var own string
	if _, leaf, box, ok := BoxOwner(cfg, boxName); ok {
		own, _, _ = buildkit.OwnCandy(leaf, box)
	}
	allCandyNames, _ := BoxCandyChain(cfg, layers, boxName)
	for _, candyName := range allCandyNames {
		layer, ok := layers[candyName]
		if !ok || candyName == own {
			continue
		}
		baked := BakeableSteps(layer.Steps())
		// vars rides the description, and the plan walk supplies it to each of this
		// candy's steps (kit's runOne): `${NAME}` substitutes from (candy var: ∪ the
		// host's env), and the same values reach the step's environment. It is the
		// RESOLVED carrier, because a container's metadata is decoded from OCI labels and
		// var: is deliberately not one.
		vars := ResolveContent(layer, img).Vars
		if layer.GetDescription() == "" && len(baked) == 0 && len(vars) == 0 {
			continue
		}
		set.Candy = append(set.Candy, spec.LabeledDescription{
			Origin:      "candy:" + candyName,
			Description: layer.GetDescription(),
			Step:        baked,
			Vars:        vars,
		})
	}

	// Box-level description + plan (namespace-aware entry — boxName may be qualified), with the
	// variables its own content declares, which its checks name.
	if _, _, box, ok := BoxOwner(cfg, boxName); ok {
		baked := BakeableSteps(box.Step)
		var vars map[string]string
		if layer, ok := layers[own]; ok {
			vars = ResolveContent(layer, img).Vars
		}
		if box.Description != "" || len(baked) > 0 {
			set.Box = append(set.Box, spec.LabeledDescription{
				Origin:      "box:" + boxName,
				Description: box.Description,
				Step:        baked,
				Vars:        vars,
			})
		}
	}

	if set.IsEmpty() {
		return nil
	}
	return set
}
