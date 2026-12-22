package deploykit

// deploy_state_test.go — sdk-level coverage for the deploy STATE-MODEL body relocated
// out of charly/deploy.go into sdk/deploykit by K5-Unit-1. The moved functions had ZERO
// sdk-level tests (the pr-validator F1/F2 finding on sdk PR #54); these tests exercise
// them LIVE in the sdk gate so (a) each would FAIL without the moved code (check-coverage
// gate) and (b) the green `go test ./...` output is a real live invocation of the moved
// code (earning `analysed on a live system` honestly).
//
// Coverage:
//   - ExportAllBox against a constructed *spec.ResolvedProject (the #67 keystone).
//   - SaveDeployConfig round-trip through a stub DeployStateHost (the 1-op
//     LoadUnifiedDeployConfig seam) + CHARLY_DEPLOY_CONFIG tempdir redirect + a stub
//     marshalNode callback (exercises LoadDeployConfig's fail-safe, and the atomic
//     tempfile+rename write). The deploy-kind-specific marshal
//     itself is tested charly-side (it lives in charly/deploy_nodeform.go).
//   - RegisterDeployStateHost seam (the charly init hook, 1-op).
//   - The pure helpers DescriptionInfo / IsSameBaseBox / RemoveBySource / RemoveByExactSource.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// --- ExportAllBox — the #67 keystone (#ResolvedProject envelope → DeployConfig) ---

// TestExportAllBox_ProjectsBoxAuthoredOverlayFromResolvedProject pins the #67 keystone:
// ExportAllBox reads the box-authored deploy-overlay surfaces (description /
// env / env_file / security / network) off the spec.ResolvedProject envelope -- NOT a
// live *Config graph. A box with at least one set field is emitted; a fully-zero box is
// skipped (the "only include if at least one field is set" guard), and a box overlay carries
// no `${version}`.
func TestExportAllBox_ProjectsBoxAuthoredOverlayFromResolvedProject(t *testing.T) {
	sec := &spec.Security{Privileged: true, CapAdd: []string{"NET_ADMIN"}}
	rp := &spec.ResolvedProject{
		Boxes: map[string]spec.ResolvedBoxView{
			"web": {
				Description: "web service",
				Env:         map[string]string{"LOG_LEVEL": "debug"},
				EnvFile:     "/etc/web.env",
				Security:    sec,
				Network:     "charly",
			},
			"empty": {}, // every overlay field zero → must be skipped
		},
	}

	dc := ExportAllBox(rp)
	if dc == nil {
		t.Fatal("ExportAllBox returned nil DeployConfig")
	}
	if len(dc.Deploy) != 1 {
		t.Fatalf("ExportAllBox produced %d entries; want 1 (the zero box must be skipped)", len(dc.Deploy))
	}
	entry, ok := dc.Deploy["web"]
	if !ok {
		t.Fatal("ExportAllBox missing the 'web' entry")
	}
	if entry.Description != "web service" {
		t.Errorf("entry.Description = %q; want %q", entry.Description, "web service")
	}
	if entry.EnvFile != "/etc/web.env" {
		t.Errorf("entry.EnvFile = %q; want /etc/web.env", entry.EnvFile)
	}
	if entry.Network != "charly" {
		t.Errorf("entry.Network = %q; want charly", entry.Network)
	}
	if !reflect.DeepEqual(entry.Env, map[string]string{"LOG_LEVEL": "debug"}) {
		t.Errorf("entry.Env = %v; want {LOG_LEVEL:debug}", entry.Env)
	}
	if entry.Security == nil || !entry.Security.Privileged || len(entry.Security.CapAdd) != 1 || entry.Security.CapAdd[0] != "NET_ADMIN" {
		t.Errorf("entry.Security = %+v; want Privileged+CapAdd[NET_ADMIN]", entry.Security)
	}

	// Determinism: re-running produces the same map (ExportAllBox sorts names internally).
	dc2 := ExportAllBox(rp)
	if !reflect.DeepEqual(dc.Deploy, dc2.Deploy) {
		t.Errorf("ExportAllBox is non-deterministic across calls")
	}
}

// TestExportAllBox_NilSafe proves the nil-receiver guard: a nil *spec.ResolvedProject
// yields an empty (non-nil) DeployConfig with a live Deploy map, so callers that range
// dc.Deploy never nil-deref.
func TestExportAllBox_NilSafe(t *testing.T) {
	dc := ExportAllBox(nil)
	if dc == nil {
		t.Fatal("ExportAllBox(nil) returned nil")
	}
	if dc.Deploy == nil {
		t.Fatal("ExportAllBox(nil) returned a DeployConfig with nil Deploy map")
	}
	if len(dc.Deploy) != 0 {
		t.Errorf("ExportAllBox(nil) produced %d entries; want 0", len(dc.Deploy))
	}
}

// --- SaveDeployConfig — the kind-blind file shell + callback round-trip ---

// TestSaveDeployConfig_RoundTrip exercises the full SaveDeployConfig write path: the
// fail-safe LoadDeployConfig re-check (through the 1-op LoadUnifiedDeployConfig seam), the
// caller-supplied marshalNode callback per entry,
// and the atomic tempfile+os.Rename write. CHARLY_DEPLOY_CONFIG redirects the write to a
// tempdir so the test never touches the operator's real per-host overlay. The marshalNode
// stub emits a simple node-form body (the deploy-kind-specific marshal lives in
// charly/deploy_nodeform.go and is tested charly-side).
func TestSaveDeployConfig_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "charly.yml")
	t.Setenv(kit.DeployConfigEnv, dest)

	// Stub the ONE host Mechanism SaveDeployConfig reaches through DeployStateHost (the
	// LoadUnified hop for the fail-safe re-check). The marshal is the caller's callback.
	stub := &StateHostMechanisms{
		LoadUnifiedDeployConfig: func(configDir string) (*DeployConfig, error) {
			return nil, nil // absent file → LoadDeployConfig returns (empty, nil) → fail-safe passes
		},
	}
	prev := DeployStateHost
	RegisterDeployStateHost(stub)
	t.Cleanup(func() { DeployStateHost = prev })

	dc := &DeployConfig{
		Deploy: map[string]DeployNode{
			"web": {
				Image: "web",
				Env:   map[string]string{"LOG_LEVEL": "info"},
			},
		},
	}

	// stubMarshalNode emits a node-form body: a mapping with the discriminator + the
	// struct-marshaled fields (a faithful miniature of charly's marshalDeployNode).
	stubMarshalNode := func(name string, node *DeployNode) (*yaml.Node, error) {
		nb, err := yaml.Marshal(node)
		if err != nil {
			return nil, err
		}
		var nd yaml.Node
		if err := yaml.Unmarshal(nb, &nd); err != nil {
			return nil, err
		}
		body := &yaml.Node{Kind: yaml.MappingNode}
		if len(nd.Content) == 1 && nd.Content[0].Kind == yaml.MappingNode {
			body = nd.Content[0]
		}
		content := &yaml.Node{Kind: yaml.MappingNode}
		value := &yaml.Node{Kind: yaml.MappingNode}
		content.Content = append(content.Content, kit.ScalarNode("pod"), value)
		for i := 0; i+1 < len(body.Content); i += 2 {
			value.Content = append(value.Content, body.Content[i], body.Content[i+1])
		}
		return content, nil
	}

	if err := SaveDeployConfig(dc, stubMarshalNode, nil, context.Background()); err != nil {
		t.Fatalf("SaveDeployConfig: %v", err)
	}

	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("reading written overlay %s: %v", dest, err)
	}
	got := string(data)
	for _, want := range []string{"web:", "pod:", "image: web", "LOG_LEVEL"} {
		if !strings.Contains(got, want) {
			t.Errorf("written overlay missing %q:\n%s", want, got)
		}
	}

	// The file must exist at the redirected path (atomic rename landed).
	if !kit.FileExists(dest) {
		t.Errorf("overlay file not present at %s after SaveDeployConfig", dest)
	}
}

// TestSaveDeployConfig_ErrorsWhenCallbackNil pins the nil-callback guard: SaveDeployConfig
// errors clearly when marshalNode is nil (the deploy-kind-specific marshal is the caller's
// responsibility — a nil callback would nil-deref inside the per-entry loop).
func TestSaveDeployConfig_ErrorsWhenCallbackNil(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(kit.DeployConfigEnv, filepath.Join(dir, "charly.yml"))
	prev := DeployStateHost
	DeployStateHost = nil // no fail-safe re-check dep when the seam is nil
	t.Cleanup(func() { DeployStateHost = prev })

	err := SaveDeployConfig(&DeployConfig{Deploy: map[string]DeployNode{"x": {Image: "x"}}}, nil, nil, context.Background())
	if err == nil {
		t.Fatal("SaveDeployConfig with nil callback returned nil; want an error")
	}
}

// --- RegisterDeployStateHost — the charly init seam (1-op) ---

// TestRegisterDeployStateHost pins the seam contract: a non-nil host is stored; a nil
// argument is ignored (the existing registration survives — charly registers once at
// init and a stray nil re-registration must not wipe it).
func TestRegisterDeployStateHost(t *testing.T) {
	prev := DeployStateHost
	t.Cleanup(func() { DeployStateHost = prev })

	DeployStateHost = nil
	h := &StateHostMechanisms{LoadUnifiedDeployConfig: func(string) (*DeployConfig, error) { return nil, nil }}
	RegisterDeployStateHost(h)
	if DeployStateHost != h {
		t.Fatal("RegisterDeployStateHost did not store the non-nil host")
	}
	// A nil re-registration must NOT wipe the live host.
	RegisterDeployStateHost(nil)
	if DeployStateHost != h {
		t.Fatal("RegisterDeployStateHost(nil) wiped the live registration")
	}
}

// --- Pure helpers (no core dep) ---

func TestDescriptionInfo(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"one line", "one line"},
		{"  trimmed  ", "trimmed"},
		{"first line\nsecond line\nthird", "first line"},
		{"  multi\n  with indent  ", "multi"},
	}
	for _, c := range cases {
		if got := DescriptionInfo(c.in); got != c.want {
			t.Errorf("DescriptionInfo(%q) = %q; want %q", c.in, got, c.want)
		}
	}
}

func TestIsSameBaseBox(t *testing.T) {
	cases := []struct {
		source, box string
		want        bool
	}{
		{"web", "web", true},
		{"web/instance", "web", true}, // instance suffix matches the base
		{"web", "other", false},
		{"other", "web", false},
		{"web/inst", "other", false},
		{"web-thing", "web", false}, // prefix must be box+"/" or exact, not a hyphen suffix
	}
	for _, c := range cases {
		if got := IsSameBaseBox(c.source, c.box); got != c.want {
			t.Errorf("IsSameBaseBox(%q, %q) = %v; want %v", c.source, c.box, got, c.want)
		}
	}
}

func TestRemoveBySource(t *testing.T) {
	entries := []spec.EnvProvideEntry{
		{Name: "A", Source: "web"},
		{Name: "B", Source: "web/inst"},
		{Name: "C", Source: "db"},
		{Name: "D", Source: "other"},
	}
	got, removed := RemoveBySource(entries, "web")
	if !removed {
		t.Error("RemoveBySource reported nothing removed; want removed=true")
	}
	if len(got) != 2 {
		t.Fatalf("RemoveBySource left %d entries; want 2 (db + other)", len(got))
	}
	for _, e := range got {
		if IsSameBaseBox(e.Source, "web") {
			t.Errorf("RemoveBySource left a web-sourced entry: %+v", e)
		}
	}

	// No match → removed=false, slice unchanged.
	got2, removed2 := RemoveBySource(entries, "nope")
	if removed2 {
		t.Error("RemoveBySource(nope) reported removed; want false")
	}
	if len(got2) != len(entries) {
		t.Errorf("RemoveBySource(nope) mutated the slice: %d → %d", len(entries), len(got2))
	}
}

func TestRemoveByExactSource(t *testing.T) {
	entries := []spec.EnvProvideEntry{
		{Name: "A", Source: "web"},
		{Name: "B", Source: "web/inst"},
		{Name: "C", Source: "db"},
	}
	// Exact match on "web" removes ONLY A — the cross-instance match is RemoveBySource's job.
	got, removed := RemoveByExactSource(entries, "web")
	if !removed {
		t.Error("RemoveByExactSource(web) reported removed=false")
	}
	if len(got) != 2 {
		t.Fatalf("RemoveByExactSource(web) left %d; want 2 (web/inst + db)", len(got))
	}
	for _, e := range got {
		if e.Source == "web" {
			t.Errorf("RemoveByExactSource left the exact 'web' source: %+v", e)
		}
	}

	_, removed2 := RemoveByExactSource(entries, "missing")
	if removed2 {
		t.Error("RemoveByExactSource(missing) reported removed; want false")
	}
}

// TestFindDeployNode covers the whole-tree name search (Cutover B unit 5, P13-KERNEL-B —
// moved from charly/k3s_post.go's findDeployNodeByName/findDeployNodePtrByName, which had
// no dedicated test coverage in charly; this closes that gap at the new home). A node may
// be found at the top level or anywhere in the ONE ordered member tree (both positions, at
// any depth); a name present nowhere in the tree returns nil.
func TestFindDeployNode(t *testing.T) {
	leaf := &DeployNode{Image: "leaf-image"}
	member := &DeployNode{Image: "member-image"}
	child := &DeployNode{
		Image: "child-image",
		Member: []spec.Member{
			{Name: "leaf", Position: spec.PositionInSubstrate, Node: leaf},
		},
	}
	root := DeployNode{
		Image: "root-image",
		Member: []spec.Member{
			{Name: "child", Position: spec.PositionInSubstrate, Node: child},
			{Name: "sidecar", Position: spec.PositionDeployLevel, Node: member},
		},
	}
	deploy := map[string]DeployNode{"stack": root}

	if got := FindDeployNode(deploy, "stack"); got == nil || got.Image != "root-image" {
		t.Errorf("FindDeployNode(stack) top-level = %v; want root-image", got)
	}
	if got := FindDeployNode(deploy, "child"); got != child {
		t.Errorf("FindDeployNode(child) in-substrate member = %v; want %v", got, child)
	}
	if got := FindDeployNode(deploy, "leaf"); got != leaf {
		t.Errorf("FindDeployNode(leaf) two-deep member = %v; want %v", got, leaf)
	}
	if got := FindDeployNode(deploy, "sidecar"); got != member {
		t.Errorf("FindDeployNode(sidecar) deploy-level member = %v; want %v", got, member)
	}
	if got := FindDeployNode(deploy, "nonexistent"); got != nil {
		t.Errorf("FindDeployNode(nonexistent) = %v; want nil", got)
	}
	if got := FindDeployNode(nil, "anything"); got != nil {
		t.Errorf("FindDeployNode(nil deploy) = %v; want nil", got)
	}
}

// TestFindVmDeployNode_AmbiguousFallbackErrors covers RCA #14 (FINAL/K5 unit
// 6a): the step-3 fallback scan (matching by vm entity when the caller's name
// doesn't key a top-level entry directly) must ERROR on 2+ candidates, never
// first-win — proven live to silently return a DIFFERENT (unrelated) deploy's
// node across separate process runs, because Go randomizes map iteration
// order per process. Steps 1-2 (exact key match) stay unambiguous by
// construction and must never error.
func TestFindVmDeployNode_AmbiguousFallbackErrors(t *testing.T) {
	deploys := map[string]DeployNode{
		// Two independent top-level vm deploys sharing one base entity —
		// the check-substrate / check-builder-vm shape (both real top-level
		// vm deploys, both `from: eval-vm`). The vm-ness is read off the
		// loader-STAMPED descent (the persisted node-form drops `target:`), so
		// these fixtures carry the trait, not the word.
		"check-substrate":  {Descent: vmDescent(), From: "eval-vm", Step: []spec.Step{{Check: "substrate step"}}},
		"check-builder-vm": {Descent: vmDescent(), From: "eval-vm", Step: []spec.Step{{Check: "builder step"}}},
		"unrelated-vm":     {Descent: vmDescent(), From: "other-base"},
		"unrelated-non-vm": {Target: "pod"},
	}

	t.Run("ambiguous fallback (2+ From matches) errors, never first-wins", func(t *testing.T) {
		_, ok, err := FindVmDeployNode(deploys, "some-caller-name", "eval-vm")
		if err == nil {
			t.Fatal("FindVmDeployNode with 2 same-base candidates: err = nil, want an ambiguity error")
		}
		if ok {
			t.Error("FindVmDeployNode with 2 same-base candidates: ok = true, want false alongside the error")
		}
	})

	t.Run("unique fallback match still succeeds", func(t *testing.T) {
		node, ok, err := FindVmDeployNode(deploys, "some-caller-name", "other-base")
		if err != nil {
			t.Fatalf("FindVmDeployNode with 1 candidate: unexpected error %v", err)
		}
		if !ok || node.From != "other-base" {
			t.Errorf("FindVmDeployNode with 1 candidate = (%+v, %v), want the unrelated-vm entry", node, ok)
		}
	})

	t.Run("exact key match (step 1) never triggers ambiguity even with same-base siblings present", func(t *testing.T) {
		node, ok, err := FindVmDeployNode(deploys, "check-substrate", "eval-vm")
		if err != nil {
			t.Fatalf("FindVmDeployNode exact-key match: unexpected error %v", err)
		}
		if !ok || node.From != "eval-vm" || len(node.Step) != 1 || node.Step[0].Check != "substrate step" {
			t.Errorf("FindVmDeployNode exact-key match = (%+v, %v), want check-substrate's own entry", node, ok)
		}
	})

	t.Run("no match at all is not an error", func(t *testing.T) {
		_, ok, err := FindVmDeployNode(deploys, "nonexistent", "nonexistent-base")
		if err != nil {
			t.Fatalf("FindVmDeployNode no-match: unexpected error %v", err)
		}
		if ok {
			t.Error("FindVmDeployNode no-match: ok = true, want false")
		}
	})

	t.Run("nil deploys map is not an error", func(t *testing.T) {
		_, ok, err := FindVmDeployNode(nil, "anything", "anything")
		if err != nil || ok {
			t.Errorf("FindVmDeployNode(nil) = (ok=%v, err=%v), want (false, nil)", ok, err)
		}
	})
}

// vmDescent is the loader-STAMPED host-libvirt vm descent — the substrate
// plugin's declared #DeployTraits (ssh venue + exclusive host-resource lease)
// projected by spec.DescentFromTraits. Every node a LoadUnified'd project or a
// per-host overlay read produces carries this shape (loaderkit.StampDeployDescents),
// so it is the realistic fixture for a persisted vm deploy node.
func vmDescent() *spec.DescentDescriptor {
	return spec.DescentFromTraits(&spec.DeployTraits{Venue: "ssh", MachineVenue: true, ExclusiveVenue: true})
}

// TestFindVmDeployNode_ReadsStampedDescentNotTargetWord is the C6 close: the
// lookup identifies a host-libvirt vm by its loader-STAMPED descent trait, never
// by a comparison against the substrate kind WORD. A persisted
// vm node carries no `target:` (the node-form discriminator supplies it at load)
// but DOES carry the stamped descent -- the shape a word-sniff cannot resolve. Fails
// without the change (a word-sniff returns not-found for a Target-less node).
func TestFindVmDeployNode_ReadsStampedDescentNotTargetWord(t *testing.T) {
	// Target deliberately ABSENT; From set (the `vm:` cross-ref a persisted vm
	// deploy always carries) so both the name-key and the entity-scan arms resolve.
	deploys := map[string]DeployNode{
		"check-vm": {Descent: vmDescent(), From: "eval-vm"},
	}
	if node, ok, err := FindVmDeployNode(deploys, "check-vm", "eval-vm"); err != nil || !ok || node.From != "eval-vm" {
		t.Fatalf("name-keyed lookup of a descent-stamped, Target-less vm node = (%+v, %v, %v); want the entry, true, nil", node, ok, err)
	}
	if _, ok, err := FindVmDeployNode(deploys, "caller-knows-only-the-entity", "eval-vm"); err != nil || !ok {
		t.Fatalf("entity scan of a descent-stamped, Target-less vm node: ok=%v err=%v; want true, nil", ok, err)
	}

	// The complement: an ssh-venue node WITHOUT the exclusive lease (the kubevirt
	// substrate) is NOT a host-libvirt vm -- IsVmVenue excludes it on the trait, where a
	// substrate-word sniff would have matched kubevirt's Target as its own word.
	kubevirt := DeployNode{Descent: spec.DescentFromTraits(&spec.DeployTraits{Venue: "ssh"}), From: "eval-vm"}
	if _, ok, _ := FindVmDeployNode(map[string]DeployNode{"kv": kubevirt}, "caller", "eval-vm"); ok {
		t.Fatal("a kubevirt node (ssh venue, no exclusive lease) must NOT resolve as a host-libvirt vm")
	}
}

// nonVmDescents is the loader-stamped descent of each kind of deployment that is no VM.
func nonVmDescents() map[string]*spec.DescentDescriptor {
	return map[string]*spec.DescentDescriptor{
		"pod":        spec.DescentFromTraits(&spec.DeployTraits{Venue: "container", ImageBacked: true, ImageContext: true}),
		"local":      spec.DescentFromTraits(&spec.DeployTraits{Venue: "shell", MachineVenue: true}),
		"kubernetes": spec.DescentFromTraits(&spec.DeployTraits{Venue: "shell", ImageContext: true, LeafOnly: true}),
		"kubevirt":   spec.DescentFromTraits(&spec.DeployTraits{Venue: "kubevirt"}),
		"external":   spec.DescentFromTraits(&spec.DeployTraits{}),
	}
}

// TestFindVmDeployNode_OtherKindIsNoVm pins that a stamped deployment of another kind is never
// returned as a VM, whatever its `from:` names.
func TestFindVmDeployNode_OtherKindIsNoVm(t *testing.T) {
	for kind, descent := range nonVmDescents() {
		deploys := map[string]DeployNode{"web": {Descent: descent, From: "arch"}}
		if node, ok, err := FindVmDeployNode(deploys, "web", "arch"); ok || err != nil {
			t.Errorf("%s: FindVmDeployNode(web) found a VM from %q (err %v), want none", kind, node.From, err)
		}
	}
}

// TestPathLeaf pins the leaf-extraction semantics — including the tolerant
// (non-error) handling of a malformed dotted path, which is what
// distinguishes it from SplitDottedPath (that one returns nil for the same
// input).
func TestPathLeaf(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"foo", "foo"},
		{"foo.bar.baz", "baz"},
		{"host", "host"},
		{"local", "local"},
		{"a..b", "b"}, // malformed (doubled dot) — still yields the raw trailing segment
	}
	for _, tc := range cases {
		if got := PathLeaf(tc.in); got != tc.want {
			t.Errorf("PathLeaf(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestClassifyNodeTarget covers the W4 pure-helpers relocation (moved from
// charly/deploy_add_cmd.go): node.Target wins when set; otherwise a
// ref-based deploy's path LEAF classifies "host"/"local" as the local
// target and everything else as pod.
func TestClassifyNodeTarget(t *testing.T) {
	cases := []struct {
		name string
		node *DeployNode
		path string
		want string
	}{
		{"node.Target wins", &DeployNode{Target: "vm"}, "anything", "vm"},
		{"nested node.Target wins over leaf", &DeployNode{Target: "kubernetes"}, "stack.web", "kubernetes"},
		{"nil node, literal host leaf -> local", nil, "host", "local"},
		{"nil node, literal local leaf -> local", nil, "local", "local"},
		{"nil node, nested host leaf -> local", nil, "stack.host", "local"},
		{"nil node, other leaf -> pod", nil, "my-app", "pod"},
		{"empty node, no Target, other leaf -> pod", &DeployNode{}, "my-app", "pod"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyNodeTarget(tc.node, tc.path); got != tc.want {
				t.Errorf("ClassifyNodeTarget(%+v, %q) = %q, want %q", tc.node, tc.path, got, tc.want)
			}
		})
	}
}

// TestSaveDeployState_PluginSideReader pins the #55 K4 config-write seam-collapse: a NON-NIL
// injected reader makes SaveDeployState persist deploy-state even when DeployStateHost is nil —
// the OUT-OF-PROCESS command:deploy case, where the write now runs plugin-side (deploykit.SaveDeployState
// with the plugin's own loader-backed reader + loader-threaded Primaries) instead of over the deleted
// "deploy-config-save-state" host seam. Without the reader param, SaveDeployState returns early at
// `if DeployStateHost == nil` and writes NOTHING, so this test FAILS on the pre-refactor code
// (check-coverage gate).
func TestSaveDeployState_PluginSideReader(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "charly.yml")
	t.Setenv(kit.DeployConfigEnv, dest)
	prev := DeployStateHost
	DeployStateHost = nil // simulate out-of-process: no charly-init host registration
	t.Cleanup(func() { DeployStateHost = prev })

	// The plugin's own loader-backed reader — a fresh, non-nil overlay (nothing on disk yet).
	reader := func() (*DeployConfig, error) {
		return &DeployConfig{Deploy: map[string]DeployNode{}}, nil
	}
	marshalNode := func(_ string, _ *DeployNode) (*yaml.Node, error) {
		content := &yaml.Node{Kind: yaml.MappingNode}
		content.Content = append(content.Content, kit.ScalarNode("pod"), &yaml.Node{Kind: yaml.MappingNode})
		return content, nil
	}

	SaveDeployState("web", "", SaveDeployStateInput{Box: "web", Target: "pod"}, marshalNode, reader, context.Background())

	if !kit.FileExists(dest) {
		t.Fatalf("SaveDeployState with a non-nil reader wrote nothing at %s (DeployStateHost==nil); the injected reader must bypass the host-only guard", dest)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("reading written overlay: %v", err)
	}
	if !strings.Contains(string(data), "web:") {
		t.Errorf("written overlay missing the deploy entry:\n%s", string(data))
	}
}

// TestApplyDeployState_KubeVirtState proves deploykit.SaveDeployState's applyDeployState
// persists a non-nil KubeVirtState (the kind:kubevirt venue identity) onto the entry —
// the mirror of the VmState path. Fails without the input.KubeVirtState write.
func TestApplyDeployState_KubeVirtState(t *testing.T) {
	dc := &DeployConfig{Deploy: map[string]DeployNode{"kv": {Target: "kubevirt"}}}
	in := SaveDeployStateInput{
		Target: "kubevirt",
		KubeVirtState: &spec.KubeVirtDeployState{
			Cluster: "prod", KubeContext: "ctx", Namespace: "vms",
			VMName: "charly-kv", BootKind: "container_disk", SSHUser: "arch",
		},
	}
	if !applyDeployState(dc, "kv", "", in) {
		t.Fatal("applyDeployState reported nothing to persist")
	}
	got := dc.Deploy["kv"].KubeVirtState
	if got == nil || got.Cluster != "prod" || got.VMName != "charly-kv" || got.SSHUser != "arch" {
		t.Fatalf("KubeVirtState not persisted: %+v", got)
	}
}

// TestApplyDeployState_EnginePersists proves the PrepareVenue state patch carries a pod
// deploy's authored `engine:` selector onto the per-host entry. `charly config` and
// `charly start` resolve their run mode from that entry, so an unwritten selector is
// silently replaced by the host-wide engine.run — the defect measured in
// opencharly/charly#1109 (podman quadlet emitted for `engine: containerd`). Fails
// without the input.Engine write.
func TestApplyDeployState_EnginePersists(t *testing.T) {
	dc := &DeployConfig{Deploy: map[string]DeployNode{}}
	if !applyDeployState(dc, "probe", "", SaveDeployStateInput{
		ResolvedImage: "probe-overlay:abc",
		Engine:        spec.EngineName("containerd"),
	}) {
		t.Fatal("applyDeployState reported nothing to persist")
	}
	if got := dc.Deploy["probe"].Engine; got != spec.EngineName("containerd") {
		t.Fatalf("Engine = %q, want containerd (the state patch dropped the authored selector)", got)
	}
}

// TestApplyDeployState_EmptyEngineDoesNotClear is the negative control for the test above:
// a state patch that selected no engine must leave an operator-authored entry alone. Without
// this arm, a future write-when-set refactor could silently erase the selector on every
// routine overlay update.
func TestApplyDeployState_EmptyEngineDoesNotClear(t *testing.T) {
	dc := &DeployConfig{Deploy: map[string]DeployNode{
		"probe": {Engine: spec.EngineName("podman")},
	}}
	if !applyDeployState(dc, "probe", "", SaveDeployStateInput{ResolvedImage: "probe-overlay:abc"}) {
		t.Fatal("applyDeployState reported nothing to persist")
	}
	if got := dc.Deploy["probe"].Engine; got != spec.EngineName("podman") {
		t.Fatalf("Engine = %q after an empty-engine patch, want the existing podman", got)
	}
}

// TestCleanDeployEntry_RemovesTheProvidesSection is opencharly/sdk#634: a removal that empties
// the provides lists must DELETE the section from the FILE. Before the fix, SaveDeployConfig
// wrote `provides:` only when the config carried one, so a nil Provides meant "nothing to write"
// and the stale section survived while the removal printed "Removed env provides from <box>" —
// measured on a real deployment: two remove runs each reported the removal and the
// `source: immich-cdi` entry survived both.
//
// FAILS WITHOUT THE CHANGE: the file still carries `provides:` (and its entry) after the clean.
// A second deploy keeps the file alive, so the assertion exercises the SAVE path rather than the
// empty-config file-removal branch.
func TestCleanDeployEntry_RemovesTheProvidesSection(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "charly.yml")
	t.Setenv(kit.DeployConfigEnv, dest)
	fixture := `provides:
    env:
        - name: IMMICH_API_URL
          value: http://charly-immich-cdi:2283/api
          source: immich-cdi
immich-cdi:
    pod:
        image: immich-cdi
other:
    pod:
        image: other
`
	if err := os.WriteFile(dest, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	// read returns a FRESH config per call, like the loader: the degraded-load guard in
	// SaveDeployConfig compares the file's deploy-key count against this read, so a closure
	// returning the MUTATED config would make the writer refuse its own write. The per-host
	// file's name-first entries are the loader's projection, not the DeployConfig wire shape,
	// so the deploy set is constructed here while the provides section is parsed from the file.
	read := func() (*DeployConfig, error) {
		b, rerr := os.ReadFile(dest)
		if rerr != nil {
			return nil, rerr
		}
		var d DeployConfig
		if uerr := yaml.Unmarshal(b, &d); uerr != nil {
			return nil, uerr
		}
		d.Deploy = map[string]DeployNode{
			"immich-cdi": {Image: "immich-cdi"},
			"other":      {Image: "other"},
		}
		return &d, nil
	}
	marshal := func(_ string, node *DeployNode) (*yaml.Node, error) {
		var n yaml.Node
		if err := yaml.Unmarshal([]byte("pod: {image: "+node.Image+"}\n"), &n); err != nil {
			return nil, err
		}
		if n.Kind == yaml.DocumentNode && len(n.Content) == 1 {
			return n.Content[0], nil
		}
		return &n, nil
	}
	CleanDeployEntry("immich-cdi", "", marshal, read, context.Background())

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("the config file was removed instead of pruned: %v", err)
	}
	if strings.Contains(string(got), "provides:") {
		t.Fatalf("the removed image's provides section survived the clean:\n%s", got)
	}
	if strings.Contains(string(got), "IMMICH_API_URL") {
		t.Fatalf("a provides entry survived the clean:\n%s", got)
	}
	if !strings.Contains(string(got), "other:") {
		t.Fatalf("the unrelated deploy entry was lost:\n%s", got)
	}
}

// TestApplyDeployState_MountPersists proves the state patch carries a deployment's mount
// placements onto the per-host entry, and that a patch with no mount leaves the entry's mount
// untouched. Fails without the input.Mount write.
func TestApplyDeployState_MountPersists(t *testing.T) {
	dc := &DeployConfig{Deploy: map[string]DeployNode{"probe": {Mount: map[string]spec.Mount{"old": {Type: "bind"}}}}}
	if !applyDeployState(dc, "probe", "", SaveDeployStateInput{ResolvedImage: "probe-overlay:abc"}) {
		t.Fatal("applyDeployState reported nothing to persist")
	}
	if got := dc.Deploy["probe"].Mount; len(got) != 1 || got["old"].Type != "bind" {
		t.Fatalf("a patch with no mount changed the entry's mount: %+v", got)
	}
	want := map[string]spec.Mount{"vault": {Type: "bind", Host: "/srv/vault"}}
	if !applyDeployState(dc, "probe", "", SaveDeployStateInput{Mount: want}) {
		t.Fatal("applyDeployState reported nothing to persist")
	}
	if got := dc.Deploy["probe"].Mount; len(got) != 1 || got["vault"] != want["vault"] {
		t.Fatalf("Mount = %+v, want %+v", got, want)
	}
}

// TestCleanDeployEntry_KeepsTheDocumentsOtherNodes: removing the last deployment removes its entry
// and nothing else (D-VOL-5) — a `volume` node the document holds survives, and a document that
// held only the deployment is removed.
func TestCleanDeployEntry_KeepsTheDocumentsOtherNodes(t *testing.T) {
	const deployment = "web:\n    pod:\n        image: web\n"
	const store = "models:\n    volume:\n        description: the shared store\n        type: bind\n        host: /srv/models\n"
	clean := func(t *testing.T, fixture string) string {
		dest := filepath.Join(t.TempDir(), "charly.yml")
		t.Setenv(kit.DeployConfigEnv, dest)
		if err := os.WriteFile(dest, []byte(fixture), 0o600); err != nil {
			t.Fatal(err)
		}
		read := func() (*DeployConfig, error) {
			return &DeployConfig{Deploy: map[string]DeployNode{"web": {Image: "web"}}}, nil
		}
		marshal := func(_ string, node *DeployNode) (*yaml.Node, error) {
			var n yaml.Node
			if err := yaml.Unmarshal([]byte("pod: {image: "+node.Image+"}\n"), &n); err != nil {
				return nil, err
			}
			return n.Content[0], nil
		}
		CleanDeployEntry("web", "", marshal, read, context.Background())
		got, err := os.ReadFile(dest)
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}

	got := clean(t, deployment+store)
	if !strings.Contains(got, "host: /srv/models") || strings.Contains(got, "image: web") {
		t.Fatalf("want the store's node without the deployment, got:\n%q", got)
	}
	if got := clean(t, deployment); got != "" {
		t.Fatalf("a document that held only the deployment stays:\n%s", got)
	}
}

// TestApplyDeployState_PodBoxIsFrom proves applyDeployState records a pod's box as the entry's
// From and leaves its Image empty: a pod authored with `from:` loads with no Image, so the save
// input names no Box, and the cross-ref is the one field that holds the box. A node that still names
// its image (a kubernetes deployment) seeds the entry's Image from Box, and an Image an entry
// already holds is never overwritten.
func TestApplyDeployState_PodBoxIsFrom(t *testing.T) {
	dc := &DeployConfig{Deploy: map[string]DeployNode{}}
	if !applyDeployState(dc, "web", "", SaveDeployStateInput{VmCrossRef: "web-box", Target: "pod"}) {
		t.Fatal("applyDeployState reported nothing to persist for a pod")
	}
	if got := dc.Deploy["web"]; got.From != "web-box" || got.Image != "" {
		t.Fatalf("pod entry From=%q Image=%q, want From=web-box and no Image", got.From, got.Image)
	}

	if !applyDeployState(dc, "kube", "", SaveDeployStateInput{Box: "registry/app:1", Target: "kubernetes"}) {
		t.Fatal("applyDeployState reported nothing to persist for a kubernetes node")
	}
	if got := dc.Deploy["kube"].Image; got != "registry/app:1" {
		t.Fatalf("kubernetes entry Image = %q, want registry/app:1", got)
	}

	applyDeployState(dc, "kube", "", SaveDeployStateInput{Box: "registry/other:2", Target: "kubernetes"})
	if got := dc.Deploy["kube"].Image; got != "registry/app:1" {
		t.Fatalf("an entry's Image was overwritten: %q, want registry/app:1", got)
	}
}
