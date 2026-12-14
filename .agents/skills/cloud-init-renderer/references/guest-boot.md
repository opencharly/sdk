# The boot steps the renderer adds, and the guest's sshd

Load this before you change `composePackages`, `composeBootCmd` or `composeRunCmd`, or when a
VM guest is not reachable over ssh.

## What the renderer prepends

User-declared lists are **extended**, never replaced, so an author who writes `package: [nginx]`
keeps ssh.

| Function | Prepends |
|---|---|
| `composePackages` | `openssh` (`openssh-server` on debian and ubuntu), `curl`, `tar`, deduplicated against the user's list |
| `composeBootCmd` | the sshd hardening drop-in (below), on every boot |
| `composeRunCmd` | `systemctl enable --now <unit>`, once per instance. `sshUnitForDistro` reads the unit name from the generated `spec.DistroSSHUnits` table: `ssh` on debian and ubuntu, `sshd` elsewhere. Every distro in the vocabulary is systemd |

## The hardening drop-in: `PerSourcePenalties no`

OpenSSH 9.8 and later penalize a source address for every connection it closes before it
authenticates. Every connection to a VM guest arrives from the one passt gateway address, so a
readiness poll such as `kit.WaitForSSH`, or any client that gives up early, locks out every other
connection from the host: they end in `kex_exchange_identification: Connection reset by peer`.

The drop-in is written in `bootcmd` because that is before sshd first starts. systemd orders
`cloud-init-network.service` before `ssh.service` and `sshd-keygen.service`, and cloud-init runs
`bootcmd`, the users module and the ssh module in that stage. So sshd cannot accept a connection
before the drop-in, the users and the host keys exist, and it reads the drop-in at its first
start. A drop-in written later reaches no running sshd: `systemctl enable --now` does not reload
a running unit.

The write is conditional: `sshd -G -o PerSourcePenalties=no` parses the configuration without
host keys and exits non-zero on an option it does not know. A guest with an older OpenSSH gets no
drop-in, because an unknown directive keeps sshd from starting. For the same reason the drop-in
is never a `write_files` entry.

The seed masks no ssh unit. `bootcmd` runs on every boot and `runcmd` only once, so a mask
paired with a `runcmd` unmask leaves a rebooted guest without sshd.

`bootcmd` can only test an sshd that is on the image's disk. A VM source therefore ships it: a
`bootstrap` source lists `openssh` or `openssh-server` in its own `package:`, and a cloud image
carries it.

**Proving a change here** takes real guests, one per distro family: after `cloud-init status
--wait`, close 40 TCP connections to the forwarded port before authenticating, log in once,
reboot, and log in again. `sshd -T` on the guest reads the files, not the running process, so it
does not show what the running sshd applies.

## Package delivery: `packages:`, or `pacman` in `runcmd`

A distro whose `spec.DistroFormats` entry is `pac` (arch, archarm, cachyos, manjaro,
endeavouros) gets no `packages:` key. Its `runcmd` starts with three entries, ahead of the
sshd start:

1. `pacman-key --init && pacman-key --populate`, because a live rolling image can ship an empty
   keyring and then no signature verifies;
2. `pacman -Sy --needed --noconfirm <union>`;
3. `systemctl try-restart sshd.service ssh.socket sshd.socket`, so a live sshd re-executes
   when the transaction upgraded openssh; otherwise it runs a newer `sshd-session` than itself
   and resets every connection with `hostkeys confused`.

`--needed` is required because cloud-init's own package module reinstalls a package that is
already present, and reinstalling openssh regenerates host keys under the running sshd. apt and
dnf leave a present package alone. `-Sy` without `-u` is deliberate: a bare `-S` fails against a
rotated mirror, a full upgrade replaces the running kernel and libraries under the deploy, and
the guest is disposable.

The choice reads `source.distro` only. The field is required and closed to `#DistroID`, so
nothing is inferred from `base_user` or the image URL.

## Tests

`TestComposeRunCmd_EveryDistroStartsSshd` and `TestRenderCloudInit_HardensSshdBeforeItStarts`
walk every id the vocabulary carries. `TestSshHardeningDropInCmd_FollowsTheGuestsSshd` runs the
`bootcmd` snippet in a real shell against a stand-in sshd that accepts, then refuses, the option.
`TestRenderCloudInit_RejectsAlpine` renders an id the vocabulary does not carry and requires the
named error.
