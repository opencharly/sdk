package deploykit

import (
	"go.yaml.in/yaml/v4"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// deploy_nodeform.go — the one DeployNode → node-form serializer. MarshalDeployNode emits the
// compact name-first node the local document (~/.config/charly/charly.yml) is read back in: the
// kind discriminator carries the full body inline, its steps written as they are authored, and
// only nested and peer members become child nodes, whose names are load-bearing.

// deployCrossRefKeys are the deploy-value scalar keys that NAME another top-level
// entity (the key equals the referenced entity's kind).
var deployCrossRefKeys = map[string]bool{
	"box": true, "vm": true, "kubernetes": true, "local": true, "kubevirt": true,
}

// MarshalDeployNode emits a DeployNode as the compact name-first node-form the per-host
// overlay loader accepts: the kind discriminator carries the FULL body inline (scalars,
// collections, the step list), and nested/peer members become child nodes
// (recursive; discriminator inferred by deployDiscForEntity). The loader-derived target /
// descent are dropped (target → the discriminator; descent → never persisted, a stored
// descent trips #DeployValue's descent?: _|_ on reload). Comment-preserving (yam/v4 node
// API).
func MarshalDeployNode(node *spec.Deploy) (*yaml.Node, error) {
	// Marshal the struct to capture all scalar/collection fields (env, port, volume, ...).
	nb, err := yaml.Marshal(node)
	if err != nil {
		return nil, err
	}
	var nd yaml.Node
	if err := yaml.Unmarshal(nb, &nd); err != nil {
		return nil, err
	}
	fullBody := &yaml.Node{Kind: yaml.MappingNode}
	if len(nd.Content) == 1 && nd.Content[0].Kind == yaml.MappingNode {
		fullBody = nd.Content[0]
	}
	// Compute the discriminator from the struct body (reads target + cross-ref keys +
	// workload indicators BEFORE the structural keys are filtered out).
	disc := deployDiscForEntity(fullBody)

	content := &yaml.Node{Kind: yaml.MappingNode}
	value := &yaml.Node{Kind: yaml.MappingNode}
	content.Content = append(content.Content, kit.ScalarNode(disc), value)
	// Copy ONLY the inline fields — skip the structural keys handled specially: target (→
	// the discriminator), the loader-built member tree (member/member_of → recursive child
	// nodes below), descent (loader-derived, never persisted) and name (the map key).
	skip := map[string]bool{"target": true, "member": true, "member_of": true, "descent": true, "name": true}
	for i := 0; i+1 < len(fullBody.Content); i += 2 {
		k, v := fullBody.Content[i], fullBody.Content[i+1]
		if skip[k.Value] {
			continue
		}
		value.Content = append(value.Content, k, v)
	}
	// Recursive child nodes — the node-form UNWRAPS the member tree: each member is a
	// direct SIBLING of the discriminator (its name load-bearing), in the ONE ordered
	// Member list's authored order — both positions flatten to siblings, and the loader
	// re-derives the position grouping from the authored depth on reload (the parse
	// preserves it), so the writer emits the flat sibling form.
	for i := range node.Member {
		m := &node.Member[i]
		if m.Node == nil {
			continue
		}
		child, cerr := MarshalDeployNode(m.Node)
		if cerr != nil {
			return nil, cerr
		}
		content.Content = append(content.Content, kit.ScalarNode(m.Name), child)
	}
	return content, nil
}

// deployDiscForEntity picks the node-form discriminator for a deploy/check entity
// whose `target:` key is about to be dropped. A same-kind cross-ref (box/vm/local/
// kubernetes) uses `deploy:` (buildDeployNode infers the workload target from it);
// the SAVE path marshals DeployNode.Target, so the disc is that target — an empty
// target with a POD-WORKLOAD indicator (image/resolved_image/publish/publication/
// volume_project_checked) is a POD (the DEFAULT substrate), and an empty target with
// NO workload is a targetless deploy GROUP (`host` is the pre-rename spelling of `local`). A pod's
// `from:` is the key a vm names its template with (D-DEP-1), so `from:` alone indicates no substrate:
// the `target:` a pod entry carries makes it a pod.
func deployDiscForEntity(body *yaml.Node) string {
	if body != nil {
		for i := 0; i+1 < len(body.Content); i += 2 {
			if deployCrossRefKeys[body.Content[i].Value] {
				return "deploy"
			}
		}
	}
	switch t := scalarFieldValue(body, "target"); t {
	case "host":
		return "local"
	case "":
		// An empty target with a POD indicator (an image: field, a realized publication
		// record, an authored publish:, a resolved_image: — the add_candy: overlay ref a pod's
		// PrepareVenue persists — volume_project_checked: — the project-declared volume persist
		// marker — or engine: — the pod-only container-engine selector a no-overlay PrepareVenue
		// persists) is a POD — the DEFAULT substrate — NOT a targetless group. A `group:` deploy
		// carries only MEMBERS and no own workload; misclassifying an image-backed pod as a group
		// writes its pod-only field under `group:`, which #GroupInput rejects at the next load (the
		// 2026-07 `charly config <image-ref>` config corruption; its sibling for resolved_image; and
		// the VolumeProjectChecked one — a BRAND-NEW pod deploy's FIRST-EVER `charly config` persists
		// a State patch carrying ONLY VolumeProjectChecked before Image/publish ever land). A truly
		// targetless deploy (members only, no workload) stays a group.
		if kit.FindMappingValue(body, "image") != nil ||
			kit.FindMappingValue(body, "resolved_image") != nil ||
			kit.FindMappingValue(body, "publication") != nil ||
			kit.FindMappingValue(body, "publish") != nil ||
			kit.FindMappingValue(body, "volume_project_checked") != nil ||
			// engine is a POD-ONLY selector (#DeployTraits.selectors: pod carries
			// engine; #GroupInput rejects it). A patch carrying ONLY the authored engine
			// (a plain no-overlay deploy, opencharly/charly#1109) therefore IS a pod entry;
			// without this it would be written as a targetless `group:` and reject `engine`
			// on the next load.
			kit.FindMappingValue(body, "engine") != nil {
			return "pod"
		}
		return "group"
	default:
		return t // pod | vm | kubernetes | local
	}
}

// scalarFieldValue returns the scalar value of key in m, or "" when absent / non-scalar.
func scalarFieldValue(m *yaml.Node, key string) string {
	if v := kit.FindMappingValue(m, key); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}
