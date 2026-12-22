## Multi-Stage Builds

### Pixi Build Stage

```dockerfile
FROM ghcr.io/opencharly/fedora-builder:2026.48.1808 AS supervisord-pixi-build
WORKDIR /home/user
COPY candy/supervisord/pixi.toml pixi.toml
RUN pixi install
```

Uses the configured builder image. No `apt-get install` needed — builder has pixi, node, npm, gcc, cmake, git.

### npm Build Stage

```dockerfile
FROM <builder> AS openclaw-npm-build
COPY candy/openclaw/package.json package.json
RUN npm install -g --prefix /npm-global
```

### AUR Build Stage — a builder like every other

A candy declares AUR packages under a distro tag (`distro: arch: aur: package: [kdotool]`), exactly as
it declares that tag's OS packages, and an image honours the declaration only when its tag chain
selects the tag (`deploykit.ResolveManagerPackages`, the same chain `ResolveCascadePackages` uses).
aur goes through the ONE builder mechanism npm, pixi, cargo and mise use: the same trigger
(`deploykit.NeedsBuilder` — a detect file or a manager declaration for this image), the same
fail-loud pre-pass (`requireBuilders`: no definition, no plugin, or no route to a builder box is a
build error naming the candy and the builder), and the same install contract. There is no box
`build:` opt-in for it and no distro `format.aur`.

The aur stage builds each candy's packages into that candy's OWN directory
(`builder.aur.package.dir`, `/tmp/aur-pkgs/{{.Candy}}`), fails when yay produced none, and extracts
them into a payload tree (`/tmp/aur-root/<candy>`):

```dockerfile
FROM ghcr.io/opencharly/arch-builder:<tag> AS kde-shell-aur-build
...
    yay -S --noconfirm --needed --builddir /tmp/aur-build --makepkgconf /tmp/makepkg.conf kdotool && \
    mkdir -p /tmp/aur-pkgs/kde-shell /tmp/aur-root/kde-shell && \
    find /tmp/aur-build -name '*.pkg.tar.zst' -exec cp {} /tmp/aur-pkgs/kde-shell/ \; && \
    { ls /tmp/aur-pkgs/kde-shell/*.pkg.tar.zst >/dev/null 2>&1 || { echo '...ZERO artifacts...' >&2; exit 1; }; } && \
    for p in /tmp/aur-pkgs/kde-shell/*.pkg.tar.zst; do bsdtar -xpf "$p" -C /tmp/aur-root/kde-shell ...; done
```

How the main image installs them is DATA (`builder.aur.package.format: pac` against the image
distro's formats, `deploykit.BuilderPackageInstall`):
- the distro serves `pac` with a `local_pkg` contract (arch, cachyos): the candy's packages are
  installed through it, so pacman resolves and tracks their dependencies —
  ```dockerfile
  COPY --from=kde-shell-aur-build /tmp/aur-pkgs/kde-shell/ /tmp/aur-pkgs/kde-shell/
  RUN <the pac local_pkg install_template over /tmp/aur-pkgs/kde-shell/*.pkg.tar.zst> && rm -rf /tmp/aur-pkgs/kde-shell
  ```
- any other distro: the payload is copied in, like every builder's (the aur plugin's own payload,
  `/tmp/aur-root/<candy>/ → /`); the package's runtime libraries must then come from that
  distro's own packages, declared under its tag.

Key details: passwordless sudo is required because yay calls `pacman -U` as root. Debug packages are disabled via a patched copy of `makepkg.conf` (the build user can't modify `/etc/` directly).

### Builder stages via OpResolve (the build-time BUILDER leg)

The pixi/npm/aur stages above are NOT rendered from an in-core `builders.<name>` vocabulary. Since C10 **both** the vocabulary builders (pixi/npm/cargo/aur/mise — selected by a candy's `pixi.toml` / `package.json` / `Cargo.toml` / `mise.toml`, or by a manager declaration such as `distro.arch.aur:` that the image's tag chain selects) **and** an OUT-OF-TREE builder selected by a candy's `external_builder: <word>` field emit their build-time multi-stage through the SAME `OpResolve` seam: the plugin returns a `spec.BuilderResolveReply` the generator splices. The stage TEMPLATES and payloads for the vocabulary builders live in the shared `sdk/kit.BuilderResolve` (imported by each `candy/plugin-builder-<word>`); the former embedded vocabulary's `stage_template`/`copy_artifact`/`copy_binary`/cargo `install_template` are gone.

- **`EmitBuilderStages`** (PRE-main-FROM, deploykit) — for each candy that needs a builder on the image (`NeedsBuilder`: a detect file, or a manager declaration the image's tag chain selects), connects the externalized builder plugin on-demand (`ensureBuildersConnected` — the SAME scoped connect the deploy build pre-pass uses, C4) and `Invoke(OpResolve)`s it (the shared `renderSeamCaller.resolveBuilderStage`, `sdk/deploykit/render_generator_from_project.go` — the former `charly/generate.go` is DELETED, K-wave 2), writing the returned `Stage` (a `FROM <ref> AS <name>` block) verbatim and caching the reply per (candy, builder) on the `Generator`. The HOST computes the render context (builder ref, stage name, copy src, uid/gid/home, filesystem-detected manifest/lockfile/build-script, the image's manager packages/options, PRE-RENDERED cache-mount flag strings) into a `spec.BuilderResolveInput`; the plugin (kit.BuilderResolve) owns the stage template.
- **`EmitBuilderArtifacts`** (POST-main-FROM, deploykit) — writes the cached reply's `CopyArtifacts` (the builder plugin's own payload, `kit.builderPayloadCopies`; skipped for a builder whose packages this image installs through `local_pkg`) + the once-per-builder `CopyBinary` (pixi → `/usr/local/bin/pixi`), deduped across candies.
- An INLINE detection builder (cargo) has no separate FROM stage — its OpResolve reply carries an `InlineFragment` (the in-candy `RUN … cargo install --path /ctx`) that `WriteCandySteps` (deploykit) splices in the candy's step sequence.
- **`EmitExternalBuilderStages` / `EmitExternalBuilderArtifacts`** (the `external_builder:` path, deploykit) run right after their detection counterparts and share `resolveBuilderStage`: a candy sets `external_builder: <word>`, the word resolves to an EXTERNAL `*grpcProvider`, and its OpResolve reply's `Stage`/`CopyArtifacts` splice the same way (it sends a MINIMAL input — candy name only — since an out-of-tree builder renders a self-contained stage).

The pod-overlay build-emit for `builder` (C1.3) renders the detection builders through the SAME `kit.BuilderResolve`, now from the plugin's own `deploykit.Generator` (the fetched `"resolved-project"` envelope, K5-Unit-6b) rather than the former in-proc host `stepEmitBuilder` (GONE), so box-build and pod-overlay share ONE render. An empty `Stage` (or, for cargo, an empty `InlineFragment`), an unresolvable word, or an Invoke error fails LOUDLY (C5) — never a silently-dropped builder stage. Both halves are egress-validated with the rest of the Containerfile before write. See `/charly-build:generate` + `/charly-internals:plugin` (placement).

### Scratch Context Stage

```dockerfile
FROM scratch AS mylib-ctx
COPY candy/mylib/ /
```

### A `command:` or plugin step is a scratch-stage consumer (opencharly/sdk#635)

`EmitCmd` emits `--mount=type=bind,from=<candy>,source=/,target=/ctx` for a literal `command:`
step **and** for a plugin verb whose provider renders an act shell — including `plugin: command`,
which carries its command in `PluginInput`, not `Command`. So `stageConsumed`
(`sdk/deploykit/candy_stage.go`) must count a `command:` op **and** a plugin op, in addition to the
`copy:` / `data:` consumers.

A candy whose plan is command-only (`layer-nodejs` / `layer-yay` in `arch-builder`) otherwise
mounts a scratch stage that was never emitted, and BuildKit resolves the mount source as
`docker.io/library/<candy>:latest` — the `arch-builder` build failure in opencharly/charly#1270,
fixed by opencharly/sdk#635 / #636 / #637. The stage may be empty when the candy has no file
sources; `emitScratchStage` already handles that without a whole-project COPY.

## Auto-Intermediate Images — one account per intermediate

`ComputeIntermediates` (`deploykit/intermediates_compute.go`) turns the candies that sibling images
share into intermediate images. Images are siblings when they have the same base and the same
account: `SiblingKey` holds the base, the user, the uid and the gid.

The intermediate runs as that account and has its home. A candy that moves into it therefore writes to the
home its consumers use, and an `env:` or `path_append:` that names `HOME` is right in every
consumer. Images with two accounts get two intermediates, also when both accounts have one uid.

`pickAutoName` names it `<base>-<last shared candy>`. It adds `-uid<N>` when the uid is not 1000, and
after that `-2`, `-3` when the name is taken.

Tests: `deploykit/intermediates_account_test.go`, `deploykit/intermediates_move_test.go`.

## Intermediate Images

Auto-generated where siblings, as defined above, share their first candies and then differ:

```
fedora (external)
  -> fedora-supervisord (auto: pixi + python + supervisord)
     -> fedora-test (adds: traefik, testapi)
     -> openclaw (adds: nodejs, openclaw)
```

`ComputeIntermediates()` uses a prefix trie to detect divergence points. `GlobalCandyOrder()` prioritizes popular layers for cache efficiency.

### Distro and formats of an intermediate

An intermediate takes `Distro` and `BuildFormats` from its parent image first, then adds the ones
its consumers have. The parent's first format stays first. A parent that is a registry image has none, so there
the consumers' values are all of them. A candy section for a format that only a consumer has
therefore still installs its packages in the intermediate.

Tests: `TestComputeIntermediates_InheritDistroFromParent`,
`TestComputeIntermediates_UnionChildBuildFormats`.

## The account a box runs as

`ResolveBox` (`buildkit/config_resolve.go`) resolves it. The account is one value: `user`, `uid`,
`gid` and `user_policy` come together from the nearest box that writes any of them, first the box
itself, then the boxes of its `from:` chain. `platform` and `tag` come from the nearest box that
writes that field.

A part of the account that this box leaves out has its default, never the value of a box further
down the chain: the name `user`, uid 1000, gid 1000, policy `auto`. The home is `/home/<name>`, and
`/root` for `root`. One case differs: a box that repeats the user name of that nearest box has the
same account, so the uid and gid it leaves out are that box's.

The source at the end of the `from:` chain names the `os` of every box of the chain. An `os` node may
name an account its images ship, in `base_user`. The policy says what to do with it:

| `user_policy` | Effect |
|---|---|
| `auto` | the box runs as `base_user` when there is one and the account writes no `user`, else as `create` |
| `adopt` | the box runs as `base_user`; an `os` without one is an error |
| `create` | the box does not run as `base_user` |

Here, running as `base_user` changes the name and the home, not the uid and the gid, and sets
`UserAdopted` on the resolved box.

`EmitBaseBootstrap` (`deploykit/bootstrap.go`) decides where the account is created:

| The box starts from | What the Containerfile gets |
|---|---|
| an image of a registry | the bootstrap, then the account as `WriteAccount` writes it |
| another box with the same user name | nothing: the base has the account |
| another box with another user name | the account as `WriteAccount` writes it |

`WriteAccount` writes it: a `RUN` that creates the name when the image does not have it, then the
`WORKDIR` of its home. For a box with `UserAdopted` it writes the `WORKDIR` alone.

`candy/plugin-build` in `opencharly/plugin-build` asks last, for a box on a registry image and
with every policy, which account of the image has the uid, through `candy/plugin-oci`. When there is
one, its name, gid and home replace the values above.

Tests: `buildkit/base_fields_test.go`, `buildkit/config_resolve_baseuser_test.go`,
`deploykit/base_account_live_test.go`.
