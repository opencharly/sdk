package vmshared

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// Golden/behavior coverage for the cloud-init renderer (cloud_init_render.go).
// These lock the CURRENT behavior of RenderCloudInit + its composable units
// (composeUsers adopt-vs-create, composePackages/composeRunCmd distro-awareness,
// ResolveKeyInjectionChannels D13 defaults) so any drift fails here rather than
// only surfacing when a VM boots. The renderer is a pure function — no bed needed.

const testPubKey = "ssh-ed25519 AAAATESTKEY user@host"

// findUserEntry returns the map entry named `name` from a composeUsers result
// (skipping the leading "default" string), or nil.
func findUserEntry(users []any, name string) map[string]any {
	for _, u := range users {
		if m, ok := u.(map[string]any); ok && m["name"] == name {
			return m
		}
	}
	return nil
}

func keyInject(pubkey string) CloudInitRuntimeParams {
	return CloudInitRuntimeParams{SSHPublicKey: pubkey, InjectKeyViaCloudInit: true}
}

// --- composeUsers: adopt vs create vs declared-merge ---

func TestComposeUsers_AdoptBaseUser(t *testing.T) {
	spec := &VmSpec{Source: VmSource{Kind: "cloud_image", Distro: "arch", BaseUser: "arch"}}
	users := composeUsers(spec, &VmCloudInit{}, keyInject(testPubKey))

	if len(users) == 0 || users[0] != "default" {
		t.Fatalf("users must start with \"default\", got %v", users)
	}
	arch := findUserEntry(users, "arch")
	if arch == nil {
		t.Fatalf("adopted user \"arch\" missing: %v", users)
	}
	// Adopt path: ONLY name + ssh_authorized_keys — never sudo/groups/shell.
	if _, hasSudo := arch["sudo"]; hasSudo {
		t.Errorf("adopt entry must not set sudo: %v", arch)
	}
	if _, hasGroups := arch["groups"]; hasGroups {
		t.Errorf("adopt entry must not set groups: %v", arch)
	}
	keys, _ := arch["ssh_authorized_keys"].([]string)
	if len(keys) != 1 || keys[0] != testPubKey {
		t.Errorf("adopt entry ssh_authorized_keys = %v, want [%q]", arch["ssh_authorized_keys"], testPubKey)
	}
}

func TestComposeUsers_CreateNewUser(t *testing.T) {
	// ssh.user set, no matching base_user → full create entry.
	spec := &VmSpec{Source: VmSource{Kind: "cloud_image", Distro: "arch"}, SSH: &VmSsh{User: "charly"}}
	users := composeUsers(spec, &VmCloudInit{}, keyInject(testPubKey))

	u := findUserEntry(users, "charly")
	if u == nil {
		t.Fatalf("created user \"charly\" missing: %v", users)
	}
	if u["sudo"] != "ALL=(ALL) NOPASSWD:ALL" {
		t.Errorf("create entry sudo = %v", u["sudo"])
	}
	if u["shell"] != "/bin/bash" {
		t.Errorf("create entry shell = %v", u["shell"])
	}
	groups, _ := u["groups"].([]string)
	if len(groups) != 1 || groups[0] != "wheel" {
		t.Errorf("create entry groups = %v, want [wheel]", u["groups"])
	}
	if keys, _ := u["ssh_authorized_keys"].([]string); len(keys) != 1 {
		t.Errorf("create entry missing ssh_authorized_keys: %v", u)
	}
}

func TestComposeUsers_DeclaredUserMergedNotDuplicated(t *testing.T) {
	// A user-declared entry whose name == sshUser gets the pubkey appended
	// (merged) rather than a second entry being created.
	spec := &VmSpec{Source: VmSource{Kind: "cloud_image", BaseUser: "arch"}}
	ci := &VmCloudInit{Users: []VmCloudInitUser{{Name: "arch", Groups: []string{"docker"}}}}
	users := composeUsers(spec, ci, keyInject(testPubKey))

	count := 0
	for _, u := range users {
		if m, ok := u.(map[string]any); ok && m["name"] == "arch" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one \"arch\" entry (merged), got %d: %v", count, users)
	}
	arch := findUserEntry(users, "arch")
	if keys, _ := arch["ssh_authorized_keys"].([]string); len(keys) != 1 {
		t.Errorf("declared user not merged with pubkey: %v", arch)
	}
	if groups, _ := arch["groups"].([]string); len(groups) != 1 || groups[0] != "docker" {
		t.Errorf("declared user's own fields lost: %v", arch)
	}
}

func TestComposeUsers_KeyGatingOff(t *testing.T) {
	spec := &VmSpec{Source: VmSource{Kind: "cloud_image", BaseUser: "arch"}}
	// InjectKeyViaCloudInit defaults false → no keys even with a pubkey present.
	rt := CloudInitRuntimeParams{SSHPublicKey: testPubKey, InjectKeyViaCloudInit: false}
	users := composeUsers(spec, &VmCloudInit{}, rt)
	if arch := findUserEntry(users, "arch"); arch != nil {
		if _, has := arch["ssh_authorized_keys"]; has {
			t.Errorf("key injection OFF must emit no ssh_authorized_keys: %v", arch)
		}
	}
}

// --- composePackages: distro-aware ssh pkg + dedup, user order preserved ---

func TestComposePackages(t *testing.T) {
	cases := []struct {
		name   string
		distro string
		user   []string
		want   []string
	}{
		{"arch minimum", "arch", nil, []string{"openssh", "curl", "tar"}},
		{"fedora minimum", "fedora", nil, []string{"openssh", "curl", "tar"}},
		{"debian server pkg", "debian", nil, []string{"openssh-server", "curl", "tar"}},
		{"ubuntu server pkg", "ubuntu", nil, []string{"openssh-server", "curl", "tar"}},
		{"user extras appended", "arch", []string{"htop", "neovim"}, []string{"openssh", "curl", "tar", "htop", "neovim"}},
		{"user dup deduped", "arch", []string{"curl", "htop"}, []string{"openssh", "curl", "tar", "htop"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := composePackages(c.user, c.distro)
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("composePackages(%v, %q) = %v, want %v", c.user, c.distro, got, c.want)
			}
		})
	}
}

// --- composeRunCmd: distro-aware sshd unit + user runcmd appended ---

// TestComposeRunCmd_EveryDistroStartsSshd walks every id the vocabulary carries: one systemd
// start of the distro's sshd unit, then the user's own runcmd entries.
func TestComposeRunCmd_EveryDistroStartsSshd(t *testing.T) {
	for _, id := range spec.DistroIDs {
		t.Run(id, func(t *testing.T) {
			got := composeRunCmd(&VmSpec{Source: VmSource{Distro: id}}, &VmCloudInit{RunCmd: []string{"echo hi"}})
			want := []any{fmt.Sprintf("systemctl enable --now %s", sshUnitForDistro(id)), "echo hi"}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("composeRunCmd(%q) = %v, want %v", id, got, want)
			}
		})
	}
}

// TestRenderCloudInit_RejectsAlpine renders an alpine cloud_image end to end and requires the
// renderer to refuse it: `alpine` is not in the distro vocabulary any more, so there is no package
// format, no sshd unit and no init to resolve — the omission is a named error at render time rather
// than a guest that boots unreachable. This is the render-level witness for the removal; the
// `composeRunCmd` witness below covers the start every remaining distro gets.
func TestRenderCloudInit_RejectsAlpine(t *testing.T) {
	sp := &VmSpec{Source: VmSource{Kind: "cloud_image", BaseUser: "alpine", Distro: "alpine"}}
	sp.CloudInit = &VmCloudInit{Package: []string{"sudo"}, RunCmd: []string{"echo user-cmd"}}
	rt := CloudInitRuntimeParams{SSHPublicKey: testPubKey, InjectKeyViaCloudInit: true, InstanceID: "iid", Hostname: "testvm"}
	_, _, _, err := RenderCloudInit(sp, rt)
	if err == nil {
		t.Fatal("RenderCloudInit accepted distro \"alpine\"; the vocabulary does not carry it, so the " +
			"sshd unit would render empty and the guest would boot unreachable with nothing naming the cause")
	}
	for _, want := range []string{"alpine", "not in the distro vocabulary"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// TestRenderCloudInit_HardensSshdBeforeItStarts renders every distro: the drop-in is the first
// bootcmd entry, ahead of the user's own, and nothing in the seed masks or unmasks ssh.socket.
// bootcmd runs on every boot and runcmd once, so a mask would leave a rebooted guest with no sshd.
func TestRenderCloudInit_HardensSshdBeforeItStarts(t *testing.T) {
	for _, id := range spec.DistroIDs {
		t.Run(id, func(t *testing.T) {
			sp := &VmSpec{Source: VmSource{Kind: "cloud_image", BaseUser: "op", Distro: id}}
			sp.CloudInit = &VmCloudInit{BootCmd: []string{"echo early"}}
			userData, _, _, err := RenderCloudInit(sp, CloudInitRuntimeParams{InstanceID: "iid", Hostname: "testvm"})
			if err != nil {
				t.Fatalf("RenderCloudInit: %v", err)
			}
			bc, _ := parseUserData(t, userData)["bootcmd"].([]any)
			if len(bc) != 2 || bc[0] != sshHardeningDropInCmd || bc[1] != "echo early" {
				t.Errorf("bootcmd = %v, want the sshd drop-in and then the user's entry", bc)
			}
			if strings.Contains(userData, "mask ssh.socket") {
				t.Errorf("the seed masks or unmasks ssh.socket:\n%s", userData)
			}
		})
	}
}

// TestSshHardeningDropInCmd_FollowsTheGuestsSshd runs the bootcmd snippet in a real shell with a
// stand-in sshd on PATH, its target moved into a temp dir: the drop-in is written when sshd accepts
// the option and not when it refuses it.
func TestSshHardeningDropInCmd_FollowsTheGuestsSshd(t *testing.T) {
	for _, c := range []struct {
		name string
		exit int
		want string
	}{
		{"sshd knows the option", 0, "PerSourcePenalties no\n"},
		{"sshd predates the option", 1, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			args := filepath.Join(dir, "args")
			fake := fmt.Sprintf("#!/bin/sh\necho \"$@\" > %s\nexit %d\n", args, c.exit)
			if err := os.WriteFile(filepath.Join(dir, "sshd"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			dropIn := filepath.Join(dir, "99.conf")
			cmd := exec.Command("sh", "-c", strings.ReplaceAll(sshHardeningDropInCmd, sshHardeningDropInPath, dropIn))
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("snippet: %v: %s", err, out)
			}
			got, err := os.ReadFile(dropIn)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("drop-in = %q, want %q", got, c.want)
			}
			asked, err := os.ReadFile(args)
			if err != nil {
				t.Fatal(err)
			}
			if want := "-G -o PerSourcePenalties=no\n"; string(asked) != want {
				t.Errorf("sshd was asked %q, want %q", asked, want)
			}
		})
	}
}

// --- ResolveKeyInjectionChannels: D13 defaults + explicit overrides ---

func TestResolveKeyInjectionChannels(t *testing.T) {
	enabled, disabled := "enabled", "disabled"
	cases := []struct {
		name              string
		spec              *VmSpec
		wantSM, wantCloud bool
	}{
		{"cloud_image defaults", &VmSpec{Source: VmSource{Kind: "cloud_image"}}, true, true},
		{"bootc defaults", &VmSpec{Source: VmSource{Kind: "bootc"}}, true, false},
		{"cloud_image disable cloud_init", &VmSpec{Source: VmSource{Kind: "cloud_image"}, SSH: &VmSsh{KeyInjection: &VmKeyInjection{CloudInit: disabled}}}, true, false},
		{"bootc enable cloud_init", &VmSpec{Source: VmSource{Kind: "bootc"}, SSH: &VmSsh{KeyInjection: &VmKeyInjection{CloudInit: enabled}}}, true, true},
		{"disable smbios", &VmSpec{Source: VmSource{Kind: "cloud_image"}, SSH: &VmSsh{KeyInjection: &VmKeyInjection{SMBIOS: disabled}}}, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sm, cloud := ResolveKeyInjectionChannels(c.spec)
			if sm != c.wantSM || cloud != c.wantCloud {
				t.Errorf("ResolveKeyInjectionChannels = (%v,%v), want (%v,%v)", sm, cloud, c.wantSM, c.wantCloud)
			}
		})
	}
}

func TestResolveCloudInitSSHUser(t *testing.T) {
	cases := []struct {
		name string
		spec *VmSpec
		want string
	}{
		{"explicit ssh.user wins", &VmSpec{Source: VmSource{Kind: "cloud_image", BaseUser: "arch"}, SSH: &VmSsh{User: "charly"}}, "charly"},
		{"base_user adopt", &VmSpec{Source: VmSource{Kind: "cloud_image", BaseUser: "ubuntu"}}, "ubuntu"},
		{"bootc fallback root", &VmSpec{Source: VmSource{Kind: "bootc"}}, "root"},
		{"cloud_image no base → empty", &VmSpec{Source: VmSource{Kind: "cloud_image"}}, ""},
		// RCA #13 (FINAL/K5 unit 6a): a check command must never SIGSEGV on any
		// input — an unresolved vm entity (e.g. an upstream entity-resolution bug)
		// must return "", not dereference spec.SSH.
		{"nil spec → empty, no panic", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := resolveCloudInitSSHUser(c.spec); got != c.want {
				t.Errorf("resolveCloudInitSSHUser = %q, want %q", got, c.want)
			}
		})
	}
}

// --- RenderCloudInit end-to-end: meta-data, the #cloud-config envelope, Extra ---

// parseUserData strips the #cloud-config prefix + returns the FIRST document.
func parseUserData(t *testing.T, userData string) map[string]any {
	t.Helper()
	body := strings.TrimPrefix(userData, "#cloud-config\n")
	if i := strings.Index(body, "\n---\n"); i >= 0 {
		body = body[:i]
	}
	var m map[string]any
	if err := yaml.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("user-data is not valid yaml: %v\n%s", err, userData)
	}
	return m
}

func TestRenderCloudInit_EnvelopeAndMeta(t *testing.T) {
	// fedora: NON-pacman (rpm), so this exercises the unchanged packages:-key path —
	// see TestRenderCloudInit_PacmanFamily_RunsPacmanNeeded for the arch/pacman shape.
	spec := &VmSpec{Source: VmSource{Kind: "cloud_image", Distro: "fedora", BaseUser: "fedora"}}
	rt := CloudInitRuntimeParams{SSHPublicKey: testPubKey, InjectKeyViaCloudInit: true, InstanceID: "iid-123", Hostname: "testvm"}
	userData, metaData, _, err := RenderCloudInit(spec, rt)
	if err != nil {
		t.Fatalf("RenderCloudInit: %v", err)
	}
	if !strings.HasPrefix(userData, "#cloud-config\n") {
		t.Errorf("user-data must start with #cloud-config:\n%s", userData)
	}
	if !strings.Contains(metaData, "instance-id: iid-123") || !strings.Contains(metaData, "local-hostname: testvm") {
		t.Errorf("meta-data missing instance-id/local-hostname:\n%s", metaData)
	}
	um := parseUserData(t, userData)
	if um["hostname"] != "testvm" {
		t.Errorf("user-data hostname = %v, want testvm", um["hostname"])
	}
	pkgs, _ := um["packages"].([]any)
	if len(pkgs) == 0 || pkgs[0] != "openssh" {
		t.Errorf("user-data packages = %v, want openssh first", um["packages"])
	}
	rc, _ := um["runcmd"].([]any)
	if len(rc) == 0 || rc[0] != "systemctl enable --now sshd" {
		t.Errorf("user-data runcmd = %v, want the sshd start first", um["runcmd"])
	}
}

// --- R10 bed finding: pacman-family package delivery moves to an idempotent
// runcmd, every other distro's render is untouched. ---
//
// Root cause (check-sidecar-pod-ephvm wedge, S3b): cloud-init's own Arch
// package-install module invokes `pacman -S` WITHOUT `--needed`, so on an
// image that already ships the D15 minimum set (every Arch cloud image does),
// it unconditionally reinstalls them — reinstalling openssh re-triggers its
// post-install host-key-regen hook while the base image's own
// socket-activated sshd is already listening, racing new connections against
// a live key-file rewrite (observed: TCP accepts, resets during
// kex_exchange_identification, guest otherwise idle — a live console capture
// of the wedge is in scratchpad/s3b-vm-wedge-evidence/). apt/dnf installs are
// naturally no-op-idempotent when the package is already present, so only
// pacman-family distros need the rewrite.

func TestRenderCloudInit_PacmanFamily_RunsPacmanNeeded(t *testing.T) {
	for _, distro := range []string{"arch", "cachyos", "manjaro", "endeavouros"} {
		t.Run(distro, func(t *testing.T) {
			spec := &VmSpec{Source: VmSource{Kind: "cloud_image", Distro: distro, BaseUser: "arch"}}
			ci := &VmCloudInit{Package: []string{"htop"}, RunCmd: []string{"echo user-cmd"}}
			spec.CloudInit = ci
			rt := CloudInitRuntimeParams{SSHPublicKey: testPubKey, InjectKeyViaCloudInit: true, InstanceID: "iid", Hostname: "testvm"}
			userData, _, _, err := RenderCloudInit(spec, rt)
			if err != nil {
				t.Fatalf("RenderCloudInit: %v", err)
			}
			um := parseUserData(t, userData)

			if _, has := um["packages"]; has {
				t.Errorf("pacman-family render must OMIT the packages: key entirely, got %v", um["packages"])
			}
			rc, _ := um["runcmd"].([]any)
			// The keyring must come FIRST: no signature verifies before it is populated, so the
			// pacman transaction below cannot succeed without it (surfaced by the charly#826 pin
			// change on a rolling image whose keyring ships empty).
			if len(rc) != 5 {
				t.Fatalf("runcmd = %v, want 5 entries [keyring, pacman, sshd-resync, sshd-enable, user-cmd]", rc)
			}
			if s, _ := rc[0].(string); !strings.Contains(s, "pacman-key --init") || !strings.Contains(s, "--populate") {
				t.Errorf("runcmd[0] = %v, want the pacman keyring init+populate — AHEAD of the transaction, or no signature can verify", rc[0])
			}
			wantPacman := "pacman -Sy --needed --noconfirm openssh curl tar htop"
			if rc[1] != wantPacman {
				t.Errorf("runcmd[1] = %q, want %q (before sshd is ever enabled)", rc[1], wantPacman)
			}
			if s, _ := rc[2].(string); !strings.Contains(s, "try-restart sshd") {
				t.Errorf("runcmd[2] = %v, want the sshd try-restart resync (a live sshd must re-exec post-upgrade binaries — hostkeys-confused guard)", rc[2])
			}
			if rc[3] != "systemctl enable --now sshd" {
				t.Errorf("runcmd[3] = %q, want the sshd-enable command", rc[3])
			}
			if rc[4] != "echo user-cmd" {
				t.Errorf("runcmd[4] = %q, want the user's own runcmd entry, order preserved", rc[4])
			}
		})
	}
}

// TestRenderCloudInit_NonPacmanUsesPackagesKey asserts the CONTAINMENT that matters
// for non-pacman distros: packages are delivered via the `packages:` cloud-config key
// and the pacman-family runcmd branch is unreachable for them.
//
// It replaces a test named "…_ByteIdenticalToPreFix", which pinned the rendered output
// against a historical baseline rather than against a behaviour. That framing was wrong
// twice over: "pre-fix" named a moment nobody can look up, and the assertion had to be
// re-baselined by every legitimate change — it had already accumulated a comment
// explaining why its own name was no longer true. A test whose name must be explained
// away is pinning an accident. What is worth pinning is the containment itself.
func TestRenderCloudInit_NonPacmanUsesPackagesKey(t *testing.T) {
	cases := []struct {
		distro       string
		wantSSHPkg   string
		wantSSHdUnit string
	}{
		{"fedora", "openssh", "sshd"},
		{"debian", "openssh-server", "ssh"},
		{"ubuntu", "openssh-server", "ssh"},
	}
	for _, c := range cases {
		t.Run(c.distro, func(t *testing.T) {
			spec := &VmSpec{Source: VmSource{Kind: "cloud_image", Distro: c.distro, BaseUser: "op"}}
			ci := &VmCloudInit{Package: []string{"htop"}, RunCmd: []string{"echo user-cmd"}}
			spec.CloudInit = ci
			rt := CloudInitRuntimeParams{SSHPublicKey: testPubKey, InjectKeyViaCloudInit: true, InstanceID: "iid", Hostname: "testvm"}
			userData, _, _, err := RenderCloudInit(spec, rt)
			if err != nil {
				t.Fatalf("RenderCloudInit: %v", err)
			}
			um := parseUserData(t, userData)

			// packages: key present with the exact union — never folded into runcmd.
			pkgs, _ := um["packages"].([]any)
			wantPkgs := []any{c.wantSSHPkg, "curl", "tar", "htop"}
			if len(pkgs) != len(wantPkgs) {
				t.Fatalf("packages = %v, want %v", pkgs, wantPkgs)
			}
			for i := range wantPkgs {
				if pkgs[i] != wantPkgs[i] {
					t.Errorf("packages[%d] = %v, want %v", i, pkgs[i], wantPkgs[i])
				}
			}
			// The containment: no pacman line for these distros, only the sshd start and the
			// user's own entry.
			rc, _ := um["runcmd"].([]any)
			wantRC := []any{
				"systemctl enable --now " + c.wantSSHdUnit,
				"echo user-cmd",
			}
			if len(rc) != len(wantRC) {
				t.Fatalf("runcmd = %v, want %v", rc, wantRC)
			}
			for i := range wantRC {
				if rc[i] != wantRC[i] {
					t.Errorf("runcmd[%d] = %v, want %v", i, rc[i], wantRC[i])
				}
			}
		})
	}
}

func TestRenderCloudInit_ExtraSecondDocument(t *testing.T) {
	spec := &VmSpec{Source: VmSource{Kind: "cloud_image", BaseUser: "arch"}}
	ci := &VmCloudInit{Extra: "#cloud-config\nfinal_message: done\n"}
	spec.CloudInit = ci
	rt := CloudInitRuntimeParams{InstanceID: "iid", InjectKeyViaCloudInit: true, SSHPublicKey: testPubKey}
	userData, _, _, err := RenderCloudInit(spec, rt)
	if err != nil {
		t.Fatalf("RenderCloudInit: %v", err)
	}
	if !strings.Contains(userData, "\n---\n") {
		t.Errorf("Extra must be appended as a second --- document:\n%s", userData)
	}
	// The Extra's own leading #cloud-config is stripped (only the envelope keeps one).
	if strings.Count(userData, "#cloud-config") != 1 {
		t.Errorf("expected exactly one #cloud-config header, got %d:\n%s", strings.Count(userData, "#cloud-config"), userData)
	}
	if !strings.Contains(userData, "final_message: done") {
		t.Errorf("Extra body missing:\n%s", userData)
	}
}
