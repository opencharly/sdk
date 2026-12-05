package deploykit

import (
	"testing"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/sdk/rawbody"
	"github.com/opencharly/spec/spec"
)

// testArtifactCandy wraps a name + artifact list into a spec.CandyReader fixture,
// mirroring charly/candy_test_helpers_test.go's testCandy (that file's own helper stays
// charly-side; CandyArtifactRegisters' test needs only the Artifact() accessor, so this
// package keeps its own minimal constructor rather than importing across the boundary).
func testArtifactCandy(name string, artifacts []spec.CandyArtifact) spec.CandyReader {
	return NewSpecCandyModel(spec.CandyModel{Name: name, Artifact: rawbody.Encode(artifacts, "artifact")}, spec.CandyView{Name: name})
}

// TestDeriveDeploymentName relocated from the deleted charly/deploy_nested_pod_test.go
// (Cone A shape 3) — DeriveDeploymentName now has two callers (candy/plugin-fleet/from_box_pod.go's
// pod path, candy/plugin-fleet/deploy_from_box.go's kubernetes path), so it lives here, R3.
func TestDeriveDeploymentName(t *testing.T) {
	cases := []struct{ ref, want string }{
		{"ghcr.io/opencharly/selkies-kde-nvidia:2026.153.1026", "selkies-kde-nvidia"},
		{"localhost/charly-selkies-kde:latest", "charly-selkies-kde"},
		{"selkies-kde-nvidia", "selkies-kde-nvidia"},
		{"docker.io/library/redis:7", "redis"},
	}
	for _, c := range cases {
		if got := DeriveDeploymentName(c.ref); got != c.want {
			t.Errorf("DeriveDeploymentName(%q) = %q, want %q", c.ref, got, c.want)
		}
	}
}

// TestCandyArtifactRegisters_NameBlind proves the collector reads each candy's OWN
// artifact declaration, never the candy's NAME — the exact axis the P13-KERNEL
// k3s-server dispatch fix targets. A candy literally named "k3s-server" contributes
// NOTHING unless it actually declares a `register:` hint on an artifact; a candy with an
// entirely different name contributes "kubeconfig" when it does declare one.
func TestCandyArtifactRegisters_NameBlind(t *testing.T) {
	unhinted := testArtifactCandy("k3s-server", []spec.CandyArtifact{
		{Name: "kubeconfig", Path: "/etc/rancher/k3s/k3s.yaml", RetrieveTo: "/tmp/x"},
	})
	hinted := testArtifactCandy("totally-different-name", []spec.CandyArtifact{
		{Name: "kubeconfig", Path: "/etc/rancher/k3s/k3s.yaml", RetrieveTo: "/tmp/x", Register: "kubeconfig"},
	})
	other := testArtifactCandy("other-candy", []spec.CandyArtifact{
		{Name: "state", Path: "/var/lib/other/state.json", RetrieveTo: "/tmp/y"},
	})

	t.Run("name k3s-server alone triggers nothing", func(t *testing.T) {
		got := CandyArtifactRegisters([]spec.CandyReader{unhinted})
		if len(got) != 0 {
			t.Fatalf("expected no register hints for a candy with no register: declaration, got %v", got)
		}
	})

	t.Run("declared register: kubeconfig triggers regardless of candy name", func(t *testing.T) {
		got := CandyArtifactRegisters([]spec.CandyReader{hinted, other})
		if !got["kubeconfig"] || len(got) != 1 {
			t.Fatalf("expected exactly {kubeconfig: true}, got %v", got)
		}
	})

	t.Run("nil/empty layers -> empty set", func(t *testing.T) {
		if got := CandyArtifactRegisters(nil); len(got) != 0 {
			t.Fatalf("expected empty set for nil layers, got %v", got)
		}
	})
}

// TestHostReverseExec_AccessorPassthrough covers the ReverseExecutor adapter the
// host-venue teardown (externalDeployTarget.Del → TeardownHostDeploy) hands to
// kit.RunReverseOps. Relocated from charly/deploy_host_helpers_test.go when
// HostReverseExec/TeardownHostDeploy moved to sdk/deploykit (P13-KERNEL, the 4/5 sdk
// lift); their end-to-end teardown is exercised live by the check-local bed's
// `charly deploy del`.
func TestHostReverseExec_AccessorPassthrough(t *testing.T) {
	e := &HostReverseExec{
		DryRun:          true,
		KeepRepoChanges: true,
		KeepServices:    false,
		Runner:          nil,
	}
	if !e.ReverseDryRun() {
		t.Errorf("ReverseDryRun = false, want true")
	}
	if !e.ReverseKeepRepoChanges() {
		t.Errorf("ReverseKeepRepoChanges = false, want true")
	}
	if e.ReverseKeepServices() {
		t.Errorf("ReverseKeepServices = true, want false")
	}
	if e.ReverseRunner() != nil {
		t.Errorf("ReverseRunner non-nil, want nil")
	}
}

// TestRenderHostPackageCommand_RepoOnlyStepConfiguresItsRepos proves a check instance's section
// whose only package is the build under test (its repos marked build_under_test) renders the
// format's host cell — its repositories stay configured (D-CHK-4) — while a production section
// with repos and no package renders nothing, as it always has, even under a template that would
// render an install from an empty package list. The fixture template stands in for a format's
// cell: it names each repo, and installs or only refreshes.
func TestRenderHostPackageCommand_RepoOnlyStepConfiguresItsRepos(t *testing.T) {
	newVocab := `{{range .Repos}}repo {{.name}}{{if .build_under_test}} (not an upgrade source){{end}}; {{end}}{{if .Packages}}install{{range .Packages}} {{.}}{{end}}{{else}}refresh{{end}}`
	oldVocab := `{{range .Repos}}repo {{.name}}; {{end}}pacman -Syu --noconfirm --needed{{range .Packages}} {{.}}{{end}}`
	cfg := func(tmpl string) *buildkit.DistroConfig {
		return &buildkit.DistroConfig{Distro: map[string]*spec.ResolvedDistro{"arch": {
			Format: map[string]*spec.Format{"pac": {Phases: &spec.PhaseSet{Install: &spec.PhaseTemplates{Install: tmpl}}}},
		}}}
	}
	bed := map[string]any{"repo": []map[string]any{{"name": "charly", "build_under_test": true}}}
	prod := map[string]any{"repo": []map[string]any{{"name": "charly"}}}
	for name, c := range map[string]struct {
		tmpl string
		step *SystemPackagesStep
		want string
	}{
		"check-instance repo-only":             {newVocab, BuildSystemPackagesStep("pac", PhaseInstall, nil, bed, nil), "repo charly (not an upgrade source); refresh"},
		"production repo-only":                 {newVocab, BuildSystemPackagesStep("pac", PhaseInstall, nil, prod, nil), ""},
		"production repo-only, old vocabulary": {oldVocab, BuildSystemPackagesStep("pac", PhaseInstall, nil, prod, nil), ""},
		"with package":                         {newVocab, BuildSystemPackagesStep("pac", PhaseInstall, []string{"jq"}, map[string]any{"package": []string{"jq"}}, nil), "install jq"},
		"neither":                              {newVocab, BuildSystemPackagesStep("pac", PhaseInstall, nil, map[string]any{}, nil), ""},
	} {
		got, err := RenderHostPackageCommand(cfg(c.tmpl), c.step)
		if err != nil || got != c.want {
			t.Errorf("%s: RenderHostPackageCommand = %q, %v; want %q", name, got, err, c.want)
		}
	}
}
