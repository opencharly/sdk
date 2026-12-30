package deploykit

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/opencharly/sdk/rawbody"

	"github.com/opencharly/spec/spec"
)

// namespace_collect_test.go — the namespace-qualified entry coverage for the whole box-collector
// family. Every collector here is fed a box reached under an IMPORT NAMESPACE (`distro.app`),
// which is how EVERY box the superproject builds is reached after the box inversion (boxes live
// in the box/<distro> submodules, mounted as import namespaces).
//
// A collector that read the qualified name through the flat, root-internal cfg.BoxConfig /
// cfg.WalkBaseChain lookups would find nothing and return an EMPTY result — so an
// imported box would bake no ai.opencharly.description (ADE's plan: label, leaving `charly check box`
// answering "No plan steps defined for this image" and exiting GREEN), no port (hence no EXPOSE),
// no volume, security, shell or alias.

// nsFixture builds a root Config importing one namespace `distro` that owns a two-level base
// chain (`app` on `base`), plus the flat candy map shared across namespaces (its keys are bare
// local names or full remote refs — never namespace-qualified, which is why a namespace-relative
// candy ref resolves against the SAME map).
func nsFixture() (*spec.Config, map[string]CandyModel) {
	sub := &spec.Config{PluginKinds: fedoraSourceKinds(), Box: spec.BoxMap{
		"base": spec.EncodeBox(spec.BoxConfig{
			From:    "fedora-image",
			Require: []spec.CandyRef{"sshd"},
		}),
		"app": spec.EncodeBox(spec.BoxConfig{
			From:        "base",
			Require:     []spec.CandyRef{"redis"},
			Description: "the app box",
			Step:        []spec.Step{{Check: "the app answers", Verb: "port", Input: map[string]any{"port": 6379}}},
			Alias:       []spec.BoxAlias{{Name: "app", Command: "/usr/bin/app"}},
			Security:    &spec.Security{CapAdd: []string{"SYS_PTRACE"}},
			Shell:       &spec.Shell{Init: "export APP=1"},
		}),
	}}
	root := &spec.Config{
		Box:         spec.BoxMap{"root-only": spec.EncodeBox(spec.BoxConfig{From: "fedora-image"})},
		PluginKinds: fedoraSourceKinds(),
		Namespaces:  map[string]*spec.Config{"distro": sub},
	}
	layers := map[string]CandyModel{
		"sshd": NewSpecCandyModel(
			spec.CandyModel{
				Endpoint: map[string]spec.Endpoint{"ssh": {Port: 2222, Transport: "tcp"}},
				// A data candy on the BASE box, so the data entries must be reached through the
				// base-chain walk, not just the leaf's own candies.
				Data: rawData([]spec.CandyData{{Src: "etc/sshd", Volume: "sshconf", Dest: "keys"}}),
				Step: []spec.Step{{Check: "sshd listens", Verb: "port", Input: map[string]any{"port": 2222}}},
			},
			spec.CandyView{Name: "sshd", Description: "openssh server"},
		),
		"redis": NewSpecCandyModel(
			spec.CandyModel{
				Endpoint: map[string]spec.Endpoint{"redis": {Port: 6379, Transport: "tcp"}},
				Security: &spec.Security{CapAdd: []string{"IPC_LOCK"}},
				Shell:    &spec.Shell{Init: "export REDIS=1"},
				Step:     []spec.Step{{Check: "the redis binary exists", Verb: "file", Input: map[string]any{"file": "/usr/bin/redis-server", "exists": true}}},
			},
			// Volumes/Aliases are read off the VIEW (specCandyAdapter.Volume/Alias), not the model.
			spec.CandyView{
				Name:        "redis",
				Description: "redis store",
				Volumes:     rawbody.Encode(map[string]spec.MountPoint{"data": {Path: "/var/lib/redis"}}, "mounts"),
				Aliases:     rawbody.Encode([]spec.CandyAlias{{Name: "r", Command: "redis-cli"}}, "aliases"),
			},
		),
	}
	return root, layers
}

func TestBoxOwner_DescendsIntoImportNamespace(t *testing.T) {
	root, _ := nsFixture()
	owner, leaf, img, ok := BoxOwner(root, "distro.app")
	if !ok {
		t.Fatal("BoxOwner(distro.app) not found — the qualified entry must descend into the namespace")
	}
	if leaf != "app" {
		t.Errorf("leaf = %q, want %q", leaf, "app")
	}
	if img.Description != "the app box" {
		t.Errorf("img.Description = %q, want the imported box's own authored description", img.Description)
	}
	if _, subOK := owner.BoxConfig("base"); !subOK {
		t.Error("owner Config must be the namespace that OWNS the box (its base refs are relative there)")
	}
	// A bare name still resolves in the root, unchanged.
	if _, _, _, rootOK := BoxOwner(root, "root-only"); !rootOK {
		t.Error("BoxOwner(root-only) must still resolve a bare root-local name")
	}
	if _, _, _, missOK := BoxOwner(root, "distro.absent"); missOK {
		t.Error("BoxOwner(distro.absent) must report not-found, not a zero-value hit")
	}
}

func TestBoxCandyChain_ImportedBoxWalksItsBaseChain(t *testing.T) {
	root, layers := nsFixture()
	got, err := BoxCandyChain(root, layers, "distro.app")
	if err != nil {
		t.Fatalf("BoxCandyChain() error = %v", err)
	}
	want := []string{"redis", "sshd"}
	if len(got) != len(want) {
		t.Fatalf("BoxCandyChain(distro.app) = %v, want %v (own candies then the base's)", got, want)
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("BoxCandyChain(distro.app)[%d] = %q, want %q", i, got[i], w)
		}
	}
}

func TestBoxDirectCandies_ImportedBoxResolvesOwnCandies(t *testing.T) {
	root, layers := nsFixture()
	got, err := BoxDirectCandies(root, layers, "distro.app")
	if err != nil {
		t.Fatalf("BoxDirectCandies() error = %v", err)
	}
	if len(got) != 1 || got[0] != "redis" {
		t.Errorf("BoxDirectCandies(distro.app) = %v, want [redis] (own candies, no base inheritance)", got)
	}
}

func TestCollectBoxEndpoints_ImportedBoxInheritsChainEndpoints(t *testing.T) {
	root, layers := nsFixture()
	got, err := CollectBoxEndpoints(root, layers, "distro.app")
	if err != nil {
		t.Fatalf("CollectBoxEndpoints() error = %v", err)
	}
	if got["ssh"].Port != 2222 || got["redis"].Port != 6379 || len(got) != 2 {
		t.Fatalf("CollectBoxEndpoints(distro.app) = %v, want ssh:2222 and redis:6379 — no endpoints means no ai.opencharly.endpoint AND no EXPOSE", got)
	}
	if want, ports := []string{"2222", "6379"}, ExposePorts(got); len(ports) != 2 || ports[0] != want[0] || ports[1] != want[1] {
		t.Fatalf("ExposePorts = %v, want %v", ports, want)
	}
}

// Two endpoints of one box never have the same address (D-VAL-15): the error names both and their
// candies. Each part of the address tells two endpoints of one port apart (D-CAP-8).
func TestCollectBoxEndpoints_OneAddressUnderTwoNames(t *testing.T) {
	collect := func(a, b map[string]spec.Endpoint) error {
		mk := func(name string, eps map[string]spec.Endpoint) CandyModel {
			return NewSpecCandyModel(spec.CandyModel{Name: name, Endpoint: eps}, spec.CandyView{Name: name})
		}
		_, err := CollectBoxEndpoints(boxCfg(map[string][]string{"app": {"a", "b"}}), map[string]CandyModel{"a": mk("a", a), "b": mk("b", b)}, "app")
		return err
	}
	web := spec.Endpoint{Port: 8080, Transport: "tcp"}
	const want = `box app: endpoint "admin" of candy %s and endpoint "web" of candy %s have the same address`
	for name, tc := range map[string]struct {
		a, b map[string]spec.Endpoint
		want string
	}{
		"two candies": {map[string]spec.Endpoint{"admin": web}, map[string]spec.Endpoint{"web": web}, fmt.Sprintf(want, "a", "b")},
		"one candy":   {map[string]spec.Endpoint{"admin": web, "web": web}, nil, fmt.Sprintf(want, "a", "a")},
	} {
		if err := collect(tc.a, tc.b); !IsEndpointConflict(err) || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %s", name, err, tc.want)
		}
	}
	for part, other := range map[string]spec.Endpoint{
		"port":      {Port: 9090, Transport: "tcp"},
		"transport": {Port: 8080, Transport: "udp"},
		"protocol":  {Port: 8080, Transport: "tcp", Protocol: "http"},
		"path":      {Port: 8080, Transport: "tcp", Path: "/api"},
		"host":      {Port: 8080, Transport: "tcp", Host: "api.example.com"},
	} {
		if err := collect(map[string]spec.Endpoint{"web": web}, map[string]spec.Endpoint{"other": other}); err != nil {
			t.Errorf("another %s is another address: %v", part, err)
		}
	}
}

func TestCollectBoxVolume_ImportedBoxCollectsCandyVolumes(t *testing.T) {
	root, layers := nsFixture()
	got, err := CollectBoxVolume(root, layers, "distro.app", nil, "/home/user", nil)
	if err != nil {
		t.Fatalf("CollectBoxVolume() error = %v", err)
	}
	if len(got) != 1 || got[0].ContainerPath != "/var/lib/redis" {
		t.Errorf("CollectBoxVolume(distro.app) = %+v, want the redis candy's /var/lib/redis volume", got)
	}
}

func TestCollectShell_ImportedBoxCollectsCandyAndBoxSections(t *testing.T) {
	root, layers := nsFixture()
	got := CollectShell(root, layers, "distro.app")
	if got == nil {
		t.Fatal("CollectShell(distro.app) = nil — an imported box must bake ai.opencharly.shell")
	}
	if len(got.Candy) != 1 || got.Candy[0].ID != "redis" {
		t.Errorf("shell candy section = %+v, want the redis candy entry", got.Candy)
	}
	if len(got.Box) != 1 {
		t.Errorf("shell box section = %+v, want the imported box's own shell entry", got.Box)
	}
}

func TestCollectBoxAlias_ImportedBoxCollectsCandyAndBoxAliases(t *testing.T) {
	root, layers := nsFixture()
	readers := make(map[string]spec.CandyReader, len(layers))
	for k, v := range layers {
		readers[k] = v
	}
	got, err := CollectBoxAlias(root, readers, "distro.app")
	if err != nil {
		t.Fatalf("CollectBoxAlias() error = %v", err)
	}
	names := map[string]string{}
	for _, a := range got {
		names[a.Name] = a.Command
	}
	if names["r"] != "redis-cli" {
		t.Errorf("aliases = %+v, want the redis candy's `r` alias", got)
	}
	if names["app"] != "/usr/bin/app" {
		t.Errorf("aliases = %+v, want the imported box's own `app` alias", got)
	}
}

func TestCollectHooks_ImportedBoxWalksChain(t *testing.T) {
	root, layers := nsFixture()
	// The fixture declares no hooks; the guard is that the walk RESOLVES the qualified box at all
	// rather than short-circuiting on a flat-lookup miss — proven via the shared chain walk.
	names, err := BoxCandyChain(root, layers, "distro.app")
	if err != nil || len(names) == 0 {
		t.Fatalf("BoxCandyChain(distro.app) = %v, %v — CollectHooks and the owned-content request read the same walk", names, err)
	}
	if got := CollectHooks(root, layers, "distro.app"); got != nil {
		t.Errorf("CollectHooks = %+v, want nil for a hook-less chain", got)
	}
}

// rawData marshals authored data entries into the IR's opaque body, matching the producer.
func rawData(d []spec.CandyData) spec.RawBody {
	b, err := json.Marshal(d)
	if err != nil {
		panic(err)
	}
	return b
}
