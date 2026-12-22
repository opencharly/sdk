package deploykit

import (
	"fmt"
	"strings"

	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// RenderDnfConfWrite renders the dnf download-tuning conf snippet (appended to
// /etc/dnf/dnf.conf before the bootstrap install). Relocated from charly (P8).
func RenderDnfConfWrite(d *spec.Dnf) string {
	if d == nil {
		return ""
	}
	var lines []string
	if d.MaxParallelDownloads > 0 {
		lines = append(lines, fmt.Sprintf("max_parallel_downloads=%d", d.MaxParallelDownloads))
	}
	if d.Fastestmirror {
		lines = append(lines, "fastestmirror=True")
	}
	if len(lines) == 0 {
		return ""
	}
	body := strings.Join(lines, "\\n") + "\\n"
	return fmt.Sprintf("printf '%s' >> /etc/dnf/dnf.conf && \\\n    ", body)
}

// WriteBootstrap emits the base-image bootstrap block: cache mounts, dnf tuning,
// bootstrap package install, distro workarounds, the go-task install, user/group
// creation (or adoption), and WORKDIR. Relocated from charly (P8); byte-identical.
func (g *Generator) WriteBootstrap(b *strings.Builder, img *buildkit.ResolvedBox) {
	b.WriteString("# Bootstrap\n")

	var distroDef *buildkit.DistroDef
	if img.DistroConfig != nil {
		distroDef = img.DistroConfig.ResolveDistro(img.Distro)
	}

	b.WriteString("RUN ")
	var cacheMounts []spec.CacheMount
	if distroDef != nil {
		cacheMounts = distroDef.Bootstrap.CacheMount
	} else if img.DistroDef != nil {
		if formatDef, ok := img.DistroDef.Format[img.Pkg]; ok {
			cacheMounts = formatDef.CacheMount
		}
	}
	b.WriteString(spec.RenderCacheMounts(cacheMounts, -1, 0, " \\\n    ", true))

	if distroDef != nil {
		b.WriteString(RenderDnfConfWrite(distroDef.Dnf))
	}

	if distroDef != nil && distroDef.Bootstrap.InstallCmd != "" && len(distroDef.Bootstrap.Package) > 0 {
		fmt.Fprintf(b, "%s %s && \\\n    ", distroDef.Bootstrap.InstallCmd, strings.Join(distroDef.Bootstrap.Package, " "))
	}

	if distroDef != nil {
		for _, w := range distroDef.Workarounds {
			b.WriteString(w + " && \\\n    ")
		}
	}

	b.WriteString("{ [ -L /usr/local ] && mkdir -p \"$(readlink /usr/local)\"; mkdir -p /usr/local/bin; } && \\\n")
	b.WriteString("    ARCH=$(uname -m) && \\\n")
	b.WriteString("    case \"$ARCH\" in x86_64) ARCH=amd64;; aarch64) ARCH=arm64;; esac && \\\n")
	// The go-task install must work on bases without curl (e.g. Alpine, which ships
	// busybox wget but no curl): try curl first, fall back to wget. The URL is held
	// in a shell var so both downloaders hit the same target.
	b.WriteString("    TASK_URL=\"https://github.com/go-task/task/releases/latest/download/task_linux_${ARCH}.tar.gz\" && \\\n")
	b.WriteString("    (curl -fsSL \"$TASK_URL\" || wget -qO- \"$TASK_URL\") | tar -xzf - -C /usr/local/bin task\n\n")

	g.WriteAccount(b, img)
}

// WriteAccount emits the account the box runs as: its creation, unless the base image ships it, and
// the WORKDIR of its home.
func (g *Generator) WriteAccount(b *strings.Builder, img *buildkit.ResolvedBox) {
	if img.UserAdopted {
		fmt.Fprintf(b, "# User %s (uid=%d) adopted from base image (declared in the embedded distro.base_user) — no useradd needed\n\n", img.User, img.UID)
	} else {
		// User creation must work on both shadow-utils bases (Fedora/Debian/Arch:
		// groupadd/useradd) and busybox bases (Alpine: addgroup/adduser). The
		// emitted shell probes for the shadow-utils tool rather than branching on
		// a distro name, so any base with either userland works. The login shell
		// is probed the same way — Alpine ships no /bin/bash.
		//
		// The guard is the NAME, not the UID (opencharly/sdk#655): the contract the
		// image goes on to declare is `USER <name>` (the WORKDIR/home and the
		// ai.opencharly.user label are name-based, and `podman exec` resolves a
		// container's configured user by name). Guarding on the uid meant a base
		// whose uid 1000 already belonged to ANOTHER account (ubuntu, a builder
		// image, a distro whose base_user differs) short-circuited the block, so
		// the declared name was never created and every exec failed with
		// `unable to find user <name>: no matching entries in passwd file`.
		// When the uid IS taken by another account, the name is still created at
		// that uid via --non-unique (useradd -o) so the uid contract holds too;
		// the second command is the fallback for a userland that rejects the
		// duplicate uid outright.
		fmt.Fprintf(b, "RUN if ! getent passwd %s >/dev/null 2>&1; then \\\n", img.User)
		b.WriteString("      LOGIN_SHELL=/bin/sh; [ -x /bin/bash ] && LOGIN_SHELL=/bin/bash; \\\n")
		b.WriteString("      if command -v useradd >/dev/null 2>&1; then \\\n")
		// The group guard must not key on the gid alone: a base can already ship a group
		// of that NAME at a different gid, in which case there is no group at img.GID
		// and `groupadd -g GID user` fails, short-circuiting the `&&`. Create a group at
		// GID only when neither the gid nor the NAME is present.
		fmt.Fprintf(b, "        (getent group %d >/dev/null 2>&1 || getent group %s >/dev/null 2>&1 || groupadd -g %d %s) && \\\n", img.GID, img.User, img.GID, img.User)
		// Four measured forms: `useradd -g <gid>` needs a group AT that gid (measured:
		// "group '9999' does not exist"), `useradd -g <name>` resolves a group at any gid
		// (measured: a group at gid 2000 accepts the account), and -o alone does not help
		// when the group is missing rather than the uid.
		fmt.Fprintf(b, "        { useradd -m -u %d -g %d -s \"$LOGIN_SHELL\" %s || useradd -o -m -u %d -g %d -s \"$LOGIN_SHELL\" %s || useradd -m -u %d -g %s -s \"$LOGIN_SHELL\" %s || useradd -o -m -u %d -g %s -s \"$LOGIN_SHELL\" %s; }; \\\n", img.UID, img.GID, img.User, img.UID, img.GID, img.User, img.UID, img.User, img.User, img.UID, img.User, img.User)
		b.WriteString("      else \\\n")
		// busybox adduser creates the same-named GROUP itself and takes -G by NAME
		// (measured: `adduser -G 1000` on Alpine dies "unknown group 1000"). Three
		// measured refusals need three forms, and each form covers exactly one of
		// them (all three measured on Alpine):
		//   1. `-u UID` alone        — uid free: creates user at UID + group `user`.
		//   2. neither `-u` nor `-G` — uid taken, group absent: "uid '1000' in use" on
		//      a base without the group → creates user at the next free uid.
		//      (But it dies "group 'user' in use" when the group ALREADY exists.)
		//   3. `-G user`, no `-u`    — group present, uid taken: creates the account at
		//      the next free uid IN the existing group.
		// A busybox userland has no --non-unique, so the uid may move; the contract is
		// the declared NAME resolving, which every form guarantees.
		fmt.Fprintf(b, "        { adduser -D -h %s -u %d -s \"$LOGIN_SHELL\" %s || adduser -D -h %s -s \"$LOGIN_SHELL\" %s || adduser -D -h %s -G %s -s \"$LOGIN_SHELL\" %s; }; \\\n", img.Home, img.UID, img.User, img.Home, img.User, img.Home, img.User, img.User)
		b.WriteString("      fi; \\\n")
		b.WriteString("    fi\n\n")
	}

	fmt.Fprintf(b, "WORKDIR %s\n\n", img.Home)
}

// EmitBaseBootstrap emits the base-stage bootstrap: a builder-rootfs ADD for a
// `from: builder:` base, then either the full WriteBootstrap (external base) or a
// USER root reset (internal base), with the box's
// account when its base has another.
func (g *Generator) EmitBaseBootstrap(b *strings.Builder, boxName string, img *buildkit.ResolvedBox) {
	if after, ok := strings.CutPrefix(img.From, "builder:"); ok {
		builderName := after
		fmt.Fprintf(b, "ADD .build/%s/%s.tar.gz /\n\n", boxName, builderName)
	}
	if img.IsExternalBase && !strings.HasPrefix(img.From, "builder:") {
		// An external base may end with a NON-ROOT `USER`: every image charly itself
		// builds does (generate.go emits `USER <uid>` for the workload user), so the
		// child build inherits it and the bootstrap RUN executes as that uid —
		// measured as `/etc/dnf/dnf.conf: Permission denied` + `tar: task: Cannot
		// open: File exists` on `base: ghcr.io/opencharly/fedora-nonfree:<calver>`
		// (sdk#515). Reset explicitly: a no-op for a distro base, REQUIRED for a
		// charly-built base, and it makes the two branches agree on the invariant
		// "the base stage starts as root".
		b.WriteString("USER root\n\n")
		g.WriteBootstrap(b, img)
	} else {
		// Internal base or builder rootfs - reset to root for candy processing
		b.WriteString("USER root\n\n")
		// A base box has its own account. A box that runs as another one brings it.
		if base, ok := g.Boxes[img.Base]; ok && base.User != img.User {
			g.WriteAccount(b, img)
		}
	}
}
