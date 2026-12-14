package vmshared

import (
	"fmt"
	"strings"

	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// CloudInitRuntimeParams — SPIKE (value-type relocation, #55 cluster 4):
// relocated to spec.CloudInitRuntimeParams (spec/spec/cloud_init_runtime_params.go).
// Zero-churn alias; RenderCloudInit (behavior) is unaffected.
type CloudInitRuntimeParams = spec.CloudInitRuntimeParams

// RenderCloudInit produces the three NoCloud seed ISO payloads from a
// VmSpec plus runtime parameters. Pure function — no filesystem or
// network calls.
//
// - userData   → written to cidata/user-data (prefixed with #cloud-config)
// - metaData   → written to cidata/meta-data (instance-id + hostname)
// - networkCfg → written to cidata/network-config (optional; empty if unset)
//
// Defaults applied automatically (D15):
//
//  1. VmSsh.User added to users: with sudo + ssh_authorized_keys
//     (if the key-injection channel is enabled AND SSHPublicKey != "")
//
//  2. Minimum packages: {<ssh-pkg>, curl, tar} unioned with the user's Packages,
//     where <ssh-pkg> is `openssh-server` on debian/ubuntu and `openssh` elsewhere.
//     Delivered via the `packages:` cloud-config key on every distro EXCEPT
//     pacman-family (arch/archarm/manjaro/endeavouros/cachyos), where it is instead
//     PREPENDED to runcmd as `pacman -Sy --needed --noconfirm <union>` (db refresh +
//     install-only; a bare -S 404s on rotated mirrors, and a full -Syu destabilizes
//     the live guest — see the runcmd comment) and the `packages:` key is omitted
//     entirely. Why: cloud-init's own package-install module invokes `pacman -S`
//     without `--needed`, so on an image that already ships the minimum set it
//     REINSTALLS them, and reinstalling openssh re-triggers its host-key-regen hook
//     while the base image's socket-activated sshd is already listening — racing a
//     live key-file rewrite against new connections. apt/dnf installs are naturally
//     no-op-idempotent when the package is present, so only the pacman-family path
//     needs the rewrite.
//
//     The branch reads Source.Distro DIRECTLY. That field is REQUIRED and closed to
//     #DistroID (schema/vm.cue), so there is nothing to infer: an omitted or
//     misspelled distro is a validation error at author time. An earlier revision
//     left it optional and inferred `arch`/`alpine` from base_user, defaulting
//     everything else to Arch/Fedora conventions — which rendered `openssh` and
//     `enable --now sshd` onto Debian-family guests and left them unreachable. That
//     inference does not exist — the renderer does not guess a distro.
//
//  3. Minimum boot steps: the sshd hardening drop-in in bootcmd (composeBootCmd), and in
//     runcmd `systemctl enable --now <unit>` (after the pacman install command on pacman-family
//     distros, per #2) — `ssh` on debian/ubuntu, `sshd` elsewhere, chosen by sshUnitForDistro
//     from the required Source.Distro.
//
//  4. charly_install: NOT a cloud-init concern — the vm deploy's PrepareVenue delivers charly
//     post-boot (auto/scp stage it; skip verifies). No charly download runcmd.
//
//  5. VmCloudInit.Extra: raw cloud-config YAML appended as a second
//     document (separated by ---) if non-empty
func RenderCloudInit(spec *VmSpec, rt CloudInitRuntimeParams) (userData, metaData, networkConfig string, err error) {
	ci := spec.CloudInit
	if ci == nil {
		ci = &VmCloudInit{}
	}

	// The FIFTH silent drop, checked ONCE at the entry point that can carry an error rather than
	// threading a result type through composeRunCmd's []any signature. See validateDistroVocabulary.
	if err := validateDistroVocabulary(spec.Source.Distro); err != nil {
		return "", "", "", err
	}

	// --- meta-data ---

	hostname := rt.Hostname
	if ci.Hostname != "" {
		hostname = ci.Hostname
	}
	metaMap := map[string]any{}
	if rt.InstanceID != "" {
		metaMap["instance-id"] = rt.InstanceID
	}
	if hostname != "" {
		metaMap["local-hostname"] = hostname
	}
	metaBytes, err := yaml.Marshal(metaMap)
	if err != nil {
		return "", "", "", fmt.Errorf("render meta-data: %w", err)
	}
	metaData = string(metaBytes)
	if err := ValidateEgress("cloud_init_meta", "cloud-init meta-data", metaBytes); err != nil {
		return "", "", "", err
	}

	// --- network-config ---

	if ci.Network != nil && len(ci.Network.Ethernets) > 0 {
		netMap := map[string]any{
			"version": 2,
		}
		if ci.Network.Version > 0 {
			netMap["version"] = ci.Network.Version
		}
		netMap["ethernets"] = ci.Network.Ethernets
		netBytes, err := yaml.Marshal(netMap)
		if err != nil {
			return "", "", "", fmt.Errorf("render network-config: %w", err)
		}
		networkConfig = string(netBytes)
		if err := ValidateEgress("cloud_init_net", "cloud-init network-config", netBytes); err != nil {
			return "", "", "", err
		}
	}

	// --- user-data ---

	userMap := map[string]any{}

	if hostname != "" {
		userMap["hostname"] = hostname
	}
	if ci.Timezone != "" {
		userMap["timezone"] = ci.Timezone
	}
	if ci.Locale != "" {
		userMap["locale"] = ci.Locale
	}

	userMap["users"] = composeUsers(spec, ci, rt)

	distro := spec.Source.Distro
	packages := composePackages(ci.Package, distro)
	pacmanFamily := hostenv.FormatForDistroID(distro) == "pac"
	if len(packages) > 0 && !pacmanFamily {
		userMap["packages"] = packages
	}

	bootcmd := composeBootCmd(ci)
	if len(bootcmd) > 0 {
		userMap["bootcmd"] = bootcmd
	}

	runcmd := composeRunCmd(spec, ci)
	if pacmanFamily && len(packages) > 0 {
		// -Sy --needed (refresh + install-only), deliberately NOT -Syu: the fresh cloud
		// image's baked pacman db is weeks stale and the Arch mirrors rotate package files,
		// so an un-refreshed install 404s the whole transaction (observed live: go-2:1.26.4
		// rotated out → rsync/go/git all failed on a fresh eval-host-vm disk). A FULL -Syu
		// on the live, mid-provision guest proved worse than the disease across three R10
		// layers: it replaced the running kernel (modprobe overlay FATAL → k3s containerd
		// dead), replaced openssh under a live sshd ("hostkeys confused", every connection
		// reset), and generally upgrades systemd/glibc beneath the services the deploy is
		// actively using. The documented -Sy partial-upgrade hazard is ACCEPTED here by
		// design: the guest is a disposable, minutes-lived provisioning target, pacman
		// resolves the named packages' OWN dep upgrades, and nothing long-lived survives
		// on the pre-upgrade library set.
		// The keyring must be initialized and populated BEFORE the first transaction. This branch
		// has always taken a different route for pacman-family (no `packages:` key -- see above),
		// and that route assumed the base image shipped a populated /etc/pacman.d/gnupg. The dated
		// Arch cloud image did; the live rolling one does not, so `-Sy` could not verify a single
		// signature and the whole provisioning transaction failed (surfaced by the charly#826 pin
		// change, filed as charly#832). `pacman-key --init` is idempotent, and a bare `--populate`
		// takes the default keyrings, so this needs no per-distro name to be right.
		keyringCmd := `sh -c 'pacman-key --init && pacman-key --populate 2>/dev/null; true'`
		pacmanCmd := "pacman -Sy --needed --noconfirm " + strings.Join(packages, " ")
		// try-restart sshd right after the install: IF openssh rode along in the dep
		// closure, a live sshd would exec a NEWER sshd-session than the parent that
		// spawned it ("internal error: hostkeys confused" — the classic Arch
		// restart-sshd-after-openssh-upgrade rule). A no-op when sshd isn't running yet
		// (the common path: composeRunCmd enables it later) or wasn't upgraded.
		sshdResync := `sh -c 'systemctl try-restart sshd.service ssh.socket sshd.socket 2>/dev/null || true'`
		runcmd = append([]any{keyringCmd, pacmanCmd, sshdResync}, runcmd...)
	}
	if len(runcmd) > 0 {
		userMap["runcmd"] = runcmd
	}

	writeFiles := composeWriteFiles(ci.WriteFiles)
	if len(writeFiles) > 0 {
		userMap["write_files"] = writeFiles
	}

	if ci.Mirrors != nil && len(ci.Mirrors.APT) > 0 {
		// cloud-init apt config (Ubuntu/Debian guests).
		userMap["apt"] = map[string]any{
			"preserve_sources_list": false,
			"primary": []map[string]any{
				{"arches": []string{"default"}, "uri": ci.Mirrors.APT[0]},
			},
		}
	}

	userBytes, err := yaml.Marshal(userMap)
	if err != nil {
		return "", "", "", fmt.Errorf("render user-data: %w", err)
	}
	// Egress gate: the rendered cloud-config (the structured user-data document,
	// before the #cloud-config header + any raw Extra passthrough) must validate
	// against Canonical's vendored schema before it reaches the seed ISO.
	if err := ValidateEgress("cloud_config", "cloud-init user-data", userBytes); err != nil {
		return "", "", "", err
	}

	var b strings.Builder
	b.WriteString("#cloud-config\n")
	b.Write(userBytes)

	if ci.Extra != "" {
		b.WriteString("---\n")
		extra := strings.TrimPrefix(ci.Extra, "#cloud-config\n")
		b.WriteString(extra)
		if !strings.HasSuffix(extra, "\n") {
			b.WriteString("\n")
		}
	}

	userData = b.String()
	return userData, metaData, networkConfig, nil
}

// composeUsers builds the cloud-init users: list. Mirrors the
// container-side user_policy pattern — adopt the upstream's
// pre-existing account when spec.Source.BaseUser is set (emit
// merge-by-name entry with only ssh_authorized_keys), otherwise
// create a new user with sudo+groups+shell.
//
// The rendered list ALWAYS starts with `- default` so cloud-init
// preserves the distro's default-user semantics (including its
// existing sudoers membership). Merge-by-name semantics mean no user
// is recreated: if an entry's Name matches an already-existing
// account, cloud-init just appends ssh_authorized_keys.
func composeUsers(spec *VmSpec, ci *VmCloudInit, rt CloudInitRuntimeParams) []any {
	sshUser := resolveCloudInitSSHUser(spec)
	baseUser := ""
	if spec != nil {
		baseUser = spec.Source.BaseUser
	}

	// Start with the distro default so cloud-init doesn't disable it.
	out := []any{"default"}

	// User-declared custom users are emitted as-is.
	mergedSSH := false
	for _, u := range ci.Users {
		entry := userEntryToMap(u)
		if u.Name == sshUser {
			applySSHDefaults(entry, rt)
			mergedSSH = true
		}
		out = append(out, entry)
	}

	if mergedSSH || sshUser == "" {
		return out
	}

	// Adopt path: the sshUser matches the upstream's pre-existing
	// account (BaseUser). Emit a minimal merge-by-name entry that only
	// appends ssh_authorized_keys. DO NOT set sudo/groups/shell —
	// trust upstream's sudoers config (Arch's arch user is in wheel
	// with NOPASSWD via /etc/sudoers.d/10-default, Ubuntu's ubuntu
	// user has equivalent, etc.).
	if baseUser != "" && sshUser == baseUser {
		entry := map[string]any{"name": sshUser}
		applySSHDefaults(entry, rt)
		out = append(out, entry)
		return out
	}

	// Create path: the sshUser is a NEW user the upstream didn't
	// ship. Emit full create-user entry with sudo, wheel membership,
	// and bash shell.
	entry := map[string]any{
		"name":   sshUser,
		"sudo":   "ALL=(ALL) NOPASSWD:ALL",
		"groups": []string{"wheel"},
		"shell":  "/bin/bash",
	}
	applySSHDefaults(entry, rt)
	out = append(out, entry)
	return out
}

// resolveCloudInitSSHUser picks the ssh user for cloud-init rendering.
// Precedence:
//  1. Explicit spec.ssh.user
//  2. spec.source.base_user (adopt path — cloud_image sources with a
//     declared upstream account)
//  3. Source-kind fallback: "root" for bootc. There is NO cloud_image fallback —
//     an earlier revision guessed "arch", and the guess is gone: a cloud_image
//     without ssh.user or base_user returns "" so the caller fails loudly rather
//     than attempting an account the image may not have.
//
// RCA #13 (FINAL/K5 unit 6a): a check command must never SIGSEGV on any
// input — nil spec (an unresolved vm entity, e.g. an upstream entity-
// resolution bug) now returns "" instead of dereferencing spec.SSH. Exported
// via the ResolveCloudInitSSHUser var-alias (exports.go) consumed by three
// charly call sites (deploy_add_cmd.go, check_cmd.go, vm_lifecycle_preresolve.go)
// — one guard covers all three (R3).
func resolveCloudInitSSHUser(spec *VmSpec) string {
	if spec == nil {
		return ""
	}
	if spec.SSH != nil && spec.SSH.User != "" {
		return spec.SSH.User
	}
	if spec.Source.BaseUser != "" {
		return spec.Source.BaseUser
	}
	if spec.Source.Kind == "bootc" {
		return "root"
	}
	return ""
}

func userEntryToMap(u VmCloudInitUser) map[string]any {
	m := map[string]any{"name": u.Name}
	if u.Sudo {
		m["sudo"] = "ALL=(ALL) NOPASSWD:ALL"
	}
	if len(u.Groups) > 0 {
		m["groups"] = u.Groups
	}
	if u.Shell != "" {
		m["shell"] = u.Shell
	}
	if u.LockPasswd != nil {
		m["lock_passwd"] = *u.LockPasswd
	}
	return m
}

// applySSHDefaults adds ssh_authorized_keys to a user entry when
// key injection via cloud-init is enabled and a pubkey exists.
func applySSHDefaults(entry map[string]any, rt CloudInitRuntimeParams) {
	if rt.InjectKeyViaCloudInit && rt.SSHPublicKey != "" {
		existing, _ := entry["ssh_authorized_keys"].([]string)
		entry["ssh_authorized_keys"] = append(existing, rt.SSHPublicKey)
	}
}

// composePackages unions charly's minimum SSH+curl+tar package set with
// the user's declared packages, preserving the user's order for extras.
//
// The minimum SSH package name is distro-aware: `openssh` on
// Arch/Fedora, `openssh-server` on Debian/Ubuntu. Without this, cloud-
// init's package-install module hard-fails on Debian (`E: Unable to
// locate package openssh`), which then fails cloud-init-network →
// cloud-init.target → qemu-guest-agent stays stuck waiting forever.
func composePackages(userPkgs []string, distro string) []string {
	sshPkg := "openssh"
	switch distro {
	case "debian", "ubuntu":
		sshPkg = "openssh-server"
	}
	minimum := []string{sshPkg, "curl", "tar"}
	seen := map[string]bool{}
	var out []string
	for _, p := range minimum {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, p := range userPkgs {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// sshUnitForDistro resolves the sshd systemd unit name: `sshd` on Arch/Fedora, `ssh` on
// Debian/Ubuntu (where the systemd unit is named `ssh.service` — `sshd.service` is just a
// symlink that systemd refuses to enable).
func sshUnitForDistro(distro string) string {
	return spec.DistroSSHUnits[distro]
}

// validateDistroVocabulary rejects an id the generated tables do not carry.
//
// `sshUnitForDistro` is a bare lookup, so an unknown id yields "" — and "" renders
// `systemctl enable --now ` with no unit name. That produces a guest that boots and is unreachable,
// with nothing in the output saying why. That is the
// same silent-drop class as the four this cutover converted to hard errors in the emitter; this one
// simply was not counted among them.
//
// The vm kind's OpValidate rejects an unknown id at author time, so this is defence in depth rather
// than the primary gate — it catches a spec that reached the renderer without passing that gate.
func validateDistroVocabulary(distro string) error {
	if distro == "" {
		return nil // absence is OpValidate's business; this function is about WRONG ids
	}
	if _, ok := spec.DistroSSHUnits[distro]; !ok {
		return fmt.Errorf("cloud-init render: source.distro %q is not in the distro vocabulary, so the "+
			"sshd unit name would render EMPTY and the guest would boot unreachable; valid ids are %v",
			distro, spec.DistroIDs)
	}
	return nil
}

// sshHardeningDropInPath is the sshd_config.d drop-in charly writes on every cloud_image VM.
// Named to sort last among any operator-authored drop-ins.
const sshHardeningDropInPath = "/etc/ssh/sshd_config.d/99-charly-guest-hardening.conf"

// sshHardeningDropInCmd turns OpenSSH's per-source penalties off, where the guest's sshd has
// them. A penalty counts every connection one source closes before authenticating, and every
// connection to a VM guest arrives from the one passt gateway address, so a readiness poll, or any
// other client, locks out the rest of the host's connections. `sshd -G` parses the configuration
// without host keys and exits non-zero on an option it does not know, so a guest whose OpenSSH
// predates the option gets no drop-in: writing it there would keep sshd from starting.
const sshHardeningDropInCmd = `sh -c 'if sshd -G -o PerSourcePenalties=no >/dev/null; then echo "PerSourcePenalties no" > ` + sshHardeningDropInPath + `; fi'`

// composeBootCmd prepends the sshd hardening drop-in to the user's bootcmd. bootcmd runs before
// cloud-init creates users and host keys, and systemd orders sshd after that stage, so the first
// sshd to accept a connection has read the drop-in.
func composeBootCmd(ci *VmCloudInit) []any {
	bootcmd := make([]any, 0, 1+len(ci.BootCmd))
	bootcmd = append(bootcmd, sshHardeningDropInCmd)
	for _, cmd := range ci.BootCmd {
		bootcmd = append(bootcmd, cmd)
	}
	return bootcmd
}

// composeRunCmd prepends charly's minimum boot task and appends the user's runcmd. charly is NOT
// installed via cloud-init — the vm deploy's PrepareVenue delivers it post-boot per
// charly_install.strategy (auto/scp stage the host binary; skip verifies presence).
//
// The task enables and starts the guest's sshd. Every distro in the vocabulary is systemd and
// source.distro is required and closed to #DistroID, so the unit name is known exactly.
func composeRunCmd(spec *VmSpec, ci *VmCloudInit) []any {
	runcmd := make([]any, 0, 1+len(ci.RunCmd))
	runcmd = append(runcmd, fmt.Sprintf("systemctl enable --now %s", sshUnitForDistro(spec.Source.Distro)))

	for _, cmd := range ci.RunCmd {
		runcmd = append(runcmd, cmd)
	}

	return runcmd
}

// composeWriteFiles turns VmCloudInitFile entries into the
// map-list shape cloud-init expects.
func composeWriteFiles(files []VmCloudInitFile) []map[string]any {
	out := make([]map[string]any, 0, len(files))
	for _, f := range files {
		m := map[string]any{
			"path":    f.Path,
			"content": f.Content,
		}
		if f.Owner != "" {
			m["owner"] = f.Owner
		}
		if f.Perms != "" {
			m["permissions"] = f.Perms
		}
		if f.Encoding != "" {
			m["encoding"] = f.Encoding
		}
		out = append(out, m)
	}
	return out
}

// ResolveKeyInjectionChannels applies the D13 auto-defaults and
// explicit-wins merging to produce the effective (smbios, cloudInit)
// toggle state for a VmSpec. Returns the booleans persisted into
// VmDeployState.KeyInjectionResolved.
func ResolveKeyInjectionChannels(spec *VmSpec) (smbios, cloudInit bool) {
	// Defaults per D13:
	//   cloud_image → {smbios: true, cloud_init: true}  (additive)
	//   bootc       → {smbios: true, cloud_init: false}
	if spec.Source.Kind == "bootc" {
		smbios, cloudInit = true, false
	} else {
		smbios, cloudInit = true, true
	}

	if spec.SSH == nil || spec.SSH.KeyInjection == nil {
		return smbios, cloudInit
	}
	kj := spec.SSH.KeyInjection
	switch kj.SMBIOS {
	case "enabled":
		smbios = true
	case "disabled":
		smbios = false
	}
	switch kj.CloudInit {
	case "enabled":
		cloudInit = true
	case "disabled":
		cloudInit = false
	}
	return smbios, cloudInit
}
