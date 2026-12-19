package stepkit

import (
	"regexp"
	"sort"
	"strings"

	"github.com/opencharly/spec/spec"
)

// checkvars_expand.go — the ${NAME[:arg]} check-variable expansion grammar, shared with every
// plugin candy that runs a plan. The check SEMANTICS that consult the core VerbCatalog
// (EffectiveDo / EffectiveContexts / InContext) stay in package main; only this
// vocabulary-independent expansion + runtime-var classification lives here.

// TestVarRefPattern matches a ${NAME} or ${NAME:arg} reference (uppercase-underscore names).
var TestVarRefPattern = regexp.MustCompile(`\$\{([A-Z_][A-Z0-9_]*)(?::([^}]+))?\}`)

// ExpandTestVars substitutes ${NAME} and ${NAME:arg} references using the supplied
// environment map.
//
// Keys in env for plain refs use just the name: env["HOME"] = "/home/user". Keys for
// parameterized refs combine name and argument with a colon: env["HOST_PORT:6379"] = "16379",
// env["VOLUME_PATH:workspace"] = "/var/lib/…".
//
// Returns the substituted string and a list of unresolved refs (in encounter order,
// deduplicated). The caller decides whether unresolved refs are an error (build-time
// validation) or a skip reason (runtime).
func ExpandTestVars(s string, env map[string]string) (string, []string) {
	seen := map[string]bool{}
	var missing []string
	out := TestVarRefPattern.ReplaceAllStringFunc(s, func(match string) string {
		sub := TestVarRefPattern.FindStringSubmatch(match)
		name, arg := sub[1], sub[2]
		key := name
		if arg != "" {
			key = name + ":" + arg
		}
		if v, ok := env[key]; ok {
			return v
		}
		if !seen[key] {
			seen[key] = true
			missing = append(missing, key)
		}
		return match // leave unresolved refs visible in output
	})
	return out, missing
}

// TestVarRefs returns the set of ${NAME[:arg]} references in s, as their fully-qualified keys
// (matching the env-map format used by ExpandTestVars). Used by the validator to catch typos
// at config time.
func TestVarRefs(s string) []string {
	matches := TestVarRefPattern.FindAllStringSubmatch(s, -1)
	var out []string
	seen := map[string]bool{}
	for _, m := range matches {
		key := m[1]
		if m[2] != "" {
			key = m[1] + ":" + m[2]
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	return out
}

// RuntimeOnlyVarPrefixes lists variable name prefixes that are only resolvable against a
// running container. scope:"build" checks must not reference these.
var RuntimeOnlyVarPrefixes = []string{
	"HOST_PORT",
	"ENDPOINT",
	"VOLUME_PATH",
	"VOLUME_CONTAINER_PATH",
	"CONTAINER_IP",
	"CONTAINER_NAME",
	"INSTANCE",
	"ENV_",
	// The step id is populated only at plan-run execution time, so it is effectively
	// runtime-only.
	"STEP_ID",
	// VM live-check intent: how many <hostdev> the VM's spec declares. Resolved only against a
	// live VM deployment (check_cmd.go VM path), so a build-scope check must not reference it.
	"VM_HOSTDEV_COUNT",
	// The sanitized deploy name of the deployment under check. Resolved only against a live
	// deployment. NOT a cluster selector: the VM live check seeds it from the SHARED kind:vm
	// ENTITY name, so cluster: "${DEPLOY_NAME}" cannot address a bed's own kubeconfig context
	// (see ResolveCheckVarsRuntime in checkvars.go and the k3s-server candy).
	"DEPLOY_NAME",
	// Cross-member address var (resolved in candy/plugin-check/members.go): the unified
	// ${HOST:<member>} (+ optional :port) lets a driven probe (a check with `on:`, or a sibling
	// deploy member) reach a SEPARATE member. Resolved only against running deployments, so a
	// build-scope check must not reference it.
	"HOST",
}

// IsRuntimeOnlyVar reports whether the given variable key (as returned by TestVarRefs) refers
// to a runtime-only value. The check matches on name prefix because parameterized vars share a
// common prefix with their arg.
func IsRuntimeOnlyVar(key string) bool {
	name := key
	if before, _, ok := strings.Cut(key, ":"); ok {
		name = before
	}
	for _, p := range RuntimeOnlyVarPrefixes {
		if name == p || strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// ExpandOpVars rewrites every ${...} reference on an Op in place using the supplied
// environment map. Returns the combined (sorted) list of unresolved refs encountered across
// all string fields.
func ExpandOpVars(c *spec.Step, env map[string]string) []string {
	seen := map[string]bool{}
	var missing []string
	record := func(unresolved []string) {
		for _, k := range unresolved {
			if !seen[k] {
				seen[k] = true
				missing = append(missing, k)
			}
		}
	}
	for _, p := range c.StringFields() {
		if *p == "" {
			continue
		}
		replaced, unresolved := ExpandTestVars(*p, env)
		*p = replaced
		record(unresolved)
	}
	// A check's verb carries its authored fields in Input, not in StringFields, so ${VAR}
	// references there expand here: one path for every verb.
	input, unresolved := ExpandAnyVars(c.Input, env)
	c.Input = input
	record(unresolved)
	sort.Strings(missing)
	return missing
}

// CollectAnyStrings returns every string within a plugin_input value (scalar string / nested
// map / list), depth-first. The READ-ONLY analogue of ExpandAnyVars: it lets the ${HOST:…}
// cross-member scan (collectHostRefs) reach a plugin verb's authored fields, which live in the
// opaque PluginInput map rather than StringFields.
func CollectAnyStrings(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case map[string]any:
		var out []string
		for _, e := range x {
			out = append(out, CollectAnyStrings(e)...)
		}
		return out
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, CollectAnyStrings(e)...)
		}
		return out
	default:
		return nil
	}
}

// ExpandAnyVars expands ${VAR} references in every string within a plugin_input value (scalar
// string / nested map / list), mutating maps and slices in place, and returns the (possibly
// rewritten) value plus the unresolved var names. Non-string scalars pass through untouched.
func ExpandAnyVars(v any, env map[string]string) (any, []string) {
	switch x := v.(type) {
	case string:
		return ExpandTestVars(x, env)
	case map[string]any:
		var missing []string
		out := make(map[string]any, len(x))
		for k, e := range x {
			ne, un := ExpandAnyVars(e, env)
			out[k] = ne
			missing = append(missing, un...)
		}
		return out, missing
	case []any:
		var missing []string
		out := make([]any, len(x))
		for i, e := range x {
			ne, un := ExpandAnyVars(e, env)
			out[i] = ne
			missing = append(missing, un...)
		}
		return out, missing
	default:
		return v, nil
	}
}
