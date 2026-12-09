package deploykit

// need_union.go — the D-CAP-6 union of declared needs, as the build's caller computes it.

import "github.com/opencharly/spec/spec"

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
// key. A nil a is allocated; a nil/empty b leaves a unchanged.
func mergeNeedMap[V any](a, b map[string]V) map[string]V {
	if len(b) == 0 {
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
