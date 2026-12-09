package deploykit

// need_union.go — the D-CAP-6 union of declared needs, as the build's caller computes it.

import "github.com/opencharly/spec/spec"

// cloneNeed returns a copy of n whose maps are fresh, so a union into it never writes into the
// source's maps (the resolved box's Need is shared state the gather must not mutate).
func cloneNeed(n spec.Need) spec.Need {
	return spec.Need{
		Env:        cloneNeedMap(n.Env),
		Parameter:  cloneNeedMap(n.Parameter),
		Secret:     cloneNeedMap(n.Secret),
		Endpoint:   cloneNeedMap(n.Endpoint),
		Network:    cloneNeedMap(n.Network),
		Harness:    cloneNeedMap(n.Harness),
		Gpu:        cloneNeedMap(n.Gpu),
		Device:     cloneNeedMap(n.Device),
		Cpu:        cloneNeedMap(n.Cpu),
		Memory:     cloneNeedMap(n.Memory),
		Storage:    cloneNeedMap(n.Storage),
		Mount:      cloneNeedMap(n.Mount),
		Nesting:    cloneNeedMap(n.Nesting),
		Isolation:  cloneNeedMap(n.Isolation),
		Privilege:  cloneNeedMap(n.Privilege),
		Driver_api: cloneNeedMap(n.Driver_api),
		Kind:       cloneNeedMap(n.Kind),
		Verb:       cloneNeedMap(n.Verb),
		Subcommand: cloneNeedMap(n.Subcommand),
		Type:       cloneNeedMap(n.Type),
		Api:        cloneNeedMap(n.Api),
	}
}

func cloneNeedMap[V any](m map[string]V) map[string]V {
	if m == nil {
		return nil
	}
	out := make(map[string]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// unionNeed merges b into a. Every map-valued capability type is the union of its entries; a key
// both declare keeps a's entry (the box's, then the candies in name order), because a conflict is
// not this layer's to resolve — D-CAP-6 makes the union the caller's, and the GRANT resolves it.
func unionNeed(a, b spec.Need) spec.Need {
	a.Env = mergeNeedMap(a.Env, b.Env)
	a.Parameter = mergeNeedMap(a.Parameter, b.Parameter)
	a.Secret = mergeNeedMap(a.Secret, b.Secret)
	a.Endpoint = mergeNeedMap(a.Endpoint, b.Endpoint)
	a.Network = mergeNeedMap(a.Network, b.Network)
	a.Harness = mergeNeedMap(a.Harness, b.Harness)
	a.Gpu = mergeNeedMap(a.Gpu, b.Gpu)
	a.Device = mergeNeedMap(a.Device, b.Device)
	a.Cpu = mergeNeedMap(a.Cpu, b.Cpu)
	a.Memory = mergeNeedMap(a.Memory, b.Memory)
	a.Storage = mergeNeedMap(a.Storage, b.Storage)
	a.Mount = mergeNeedMap(a.Mount, b.Mount)
	a.Nesting = mergeNeedMap(a.Nesting, b.Nesting)
	a.Isolation = mergeNeedMap(a.Isolation, b.Isolation)
	a.Privilege = mergeNeedMap(a.Privilege, b.Privilege)
	a.Driver_api = mergeNeedMap(a.Driver_api, b.Driver_api)
	a.Kind = mergeNeedMap(a.Kind, b.Kind)
	a.Verb = mergeNeedMap(a.Verb, b.Verb)
	a.Subcommand = mergeNeedMap(a.Subcommand, b.Subcommand)
	a.Type = mergeNeedMap(a.Type, b.Type)
	a.Api = mergeNeedMap(a.Api, b.Api)
	return a
}

// mergeNeedMap adds b's entries b does not already hold into a, leaving a's entry on a duplicate
// key. A nil a is allocated; a nil b (the type is ABSENT) leaves a unchanged. An EMPTY, non-nil
// b is itself a declaration (`gpu: {}` — any vendor, D-HW-9), so it makes a non-nil too; the
// nil/empty distinction is the contract, and dropping it loses the need.
func mergeNeedMap[V any](a, b map[string]V) map[string]V {
	if b == nil {
		return a
	}
	if a == nil {
		a = make(map[string]V, len(b))
	}
	for k, v := range b {
		if _, ok := a[k]; !ok {
			a[k] = v
		}
	}
	return a
}
