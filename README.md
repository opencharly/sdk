# opencharly/sdk — the OpenCharly plugin SDK

The module every OpenCharly plugin imports — and the mechanism library charly
core itself consumes. The wire/IR/param TYPES, the gRPC proto contract, and the
CUE schema source it all derives from live in a SEPARATE contract module,
**`github.com/opencharly/spec`**; this SDK is a CONSUMER of that module (it does
NOT own or generate them). What this repo owns:

- **`/` (package `sdk`)** — the D-PROTO-2 descriptor serve surface (`Serve`,
  `CheckRow`, `Main`, `IsServeMode`), the host-descriptor executor client (`Executor`,
  `ExecutorFromHost`, `ExecutorForInvoke`), the `describe` answer (`Meta`,
  `NewMeta`: the plugin's module and its methods per key), and the streaming
  channel primitives (`RelayChannel`, `SequenceGate`, `ReplayBuffer`). It
  consumes the wire types + proto stubs from `github.com/opencharly/spec`
  (`spec`, `proto`) and the schema-concatenation contract
  (`spec/schemaconcat`).
- **`kit/`** — pure helpers for plugin authors (check-verb contract, deploy
  walk, shell/render/calver utilities, the shared process launch/lifecycle
  helpers). Imports only stdlib (+ `x/sys/unix`) + the `spec` module + `vmshared`
  + `yamledit` + yaml.
- **`yamledit/`** — changes a YAML document and keeps the bytes of what does not
  change (`Edit`), and gives a plain value the comments and the order of the YAML
  it replaces (`Reshape`).
- **`deploykit/`** — the InstallPlan step VOCABULARY: the concrete deploy/render
  steps (quadlet, volumes, VM addressing, artifact retrieval, candy adapters)
  plugins compose over the shared IR.
- **`buildkit/`** — the pure Containerfile render/compute machinery.
- **`enginekit/`** — the container-engine client mechanism (the single place
  that talks to podman/docker).
- **`agentkit/`** — the agent control plane: transport-independent workflow
  invariants (`Workflow`) and the daemon-free durable record store (`Store`).
- **`vmshared/`** — VM rendering + orchestration types shared by charly core
  and the VM-facing plugins (libvirt YAML/XML, qemu argv, cloud-init, OVMF,
  SMBIOS, ssh client/tunnel helpers).

## Versioning

Go module tags follow **`v0.<YYYYDDD>.<HHMM with leading zeros stripped>`**,
derived from the same UTC CalVer the superproject uses for its
`v<YYYY.DDD.HHMM>` release tags (which are NOT valid Go module versions).
Mapping example: superproject `v2026.185.0751` ⇄ sdk `v0.2026185.751`. Tags are
immutable and add-only; minor (`YYYYDDD`) and patch (minutes-of-day) sort
chronologically under semver comparison.

No version decides whether a plugin fits (D-SCH-5): every message is validated against its
definition (D-PROTO-6), and a plugin's CUE module comes from the image or the tree of its
rev (D-SCH-8). The transport is owned by `github.com/opencharly/spec/transport`: the plugin serves on the
descriptor `CHARLY_PLUGIN_SOCKET` numbers and reaches core on the descriptor
`CHARLY_HOST_SOCKET` numbers (D-PROTO-2).

## Schema + wire types

The CUE schema source (the single source of truth for the `charly.yml` ingress
schema), the generated Go param + wire types, the gRPC proto contract, and the
whole `cue exp gengotypes` / proto codegen pipeline live in
**`github.com/opencharly/spec`** — NOT in this repo. This SDK requires a tagged
`spec` release and imports its `spec`, `proto`, and `spec/schemaconcat`
packages. To change the schema or a wire type, edit and regenerate in the
`opencharly/spec` module, tag it, then bump the `require github.com/opencharly/spec`
version here.

## Consumers

- **charly core** (`github.com/opencharly/charly/charly`) requires this module
  and mounts this repo as the `sdk/` git submodule (in-tree builds resolve via
  `replace github.com/opencharly/sdk => ../sdk`).
- **Every plugin candy** (`candy/plugin-*` in the charly monorepo, and any
  out-of-tree plugin) requires ONLY this module — never charly core. An
  out-of-tree plugin requires a tagged version; in-monorepo candies use
  `replace github.com/opencharly/sdk => ../../sdk`.

Authoring reference: the `/charly-internals:plugin` skill in the
`opencharly/plugins` marketplace.
