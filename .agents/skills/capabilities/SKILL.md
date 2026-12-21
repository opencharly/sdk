---
name: capabilities
description: |-
  OCI label contract, the BoxMetadata type, CapabilityLabelMap completeness, LabelService round-trip, source-less deploy via `charly deploy from-box`, or adding an OCI label. Use before any of those.
---

# Capabilities — the OCI-label runtime contract

Every opencharly image carries what it can do, needs and provides as `ai.opencharly.*` OCI labels. This skill documents the contract, the Go type behind it, the completeness test, and the source-less deploy path it enables.

| Part | Where |
|---|---|
| the field → label map and `CapabilitiesFromLabels` | `deploykit/capabilities.go` |
| the label names | `spec/label_consts.go` of the spec module |
| `BoxMetadata`, generated from CUE | `schema/boxmetadata.cue` → `spec/cue_types_gen.go` of the spec module |
| `ExtractMetadata`, `InspectLabels` | `container/box_metadata_coneb.go` of the spec module |

`charly box labels <ref>` prints an image's labels: the whole contract sorted, `--format <key>` for one raw value with a non-zero exit when it is absent, `--all` for other labels too. It is the check of an emitted artifact (C8).

**Boundary-law note.** The `ai.opencharly.*` label contract is a **resolved-envelope** contract, not a typed-kind one (`/charly-internals:plugin` "The kernel/plugin boundary law"): an image advertises what it provides / needs / can do as generic label DATA that any consumer reads by key — the kernel never imports a concrete kind's `spec.<Kind>` type to interpret a label. A new capability field is generic label vocabulary (Data), gated by `TestCapabilityLabelCompleteness`; it never adds a per-kind branch.

## The `BoxMetadata` type

`spec.BoxMetadata` is the contract as a Go type. A field added to it is part of the contract, so it needs a `CapabilityLabelMap` entry, or the completeness test fails.

## `CapabilityLabelMap` — field → OCI-label name

The map has an entry for every field of `BoxMetadata`, in the order of its fields.

Key entries:

| Field | Label const | What it stores |
|---|---|---|
| `Version` | `LabelVersion` (`ai.opencharly.version`) | Read, never emitted: the local-image resolver orders by it when an image has one, else by the `:<calver>` build tag (`container/local_image_coneb.go` of the spec module). The label that tells a charly image from another is `ai.opencharly.box`. |
| `CandyVersion` | `LabelCandyVersion` (`ai.opencharly.candy_version`) | The git tag the candy was fetched at, set by the loader (`loaderkit/scan_orchestrate.go`). |
| `Service` | `LabelService` (`ai.opencharly.service`) | A JSON array of `CapabilityService`, not just names. See *LabelService*. |
| `Init` | `LabelInit` | Init system name (supervisord / systemd / none). |
| `InitDef` | `LabelInitDef` (`ai.opencharly.init_def`) | `*CapabilityInitDef`: `entrypoint`, `fallback_entrypoint`, `management_tool`, `management_commands`. The only source of the container entrypoint (`kit.ResolveEntrypointFromMeta`) and of service management in the container; an image without it is an error naming the rebuild. |
| `ServiceNames` | the label the init names (`meta.InitLabelKey`) | The names of the services of that init. The map lists it under `LabelInit`, because its own label's name depends on the init. |
| `Description` | `LabelDescription` (`ai.opencharly.description`) | **Three-section `{candy, box, deploy}` `LabelDescriptionSet`** — the self-description baked into the image. Each `LabeledDescription` carries a `Description` string plus a `Plan []Step` list (each step is an intent keyword `run:`/`check:`/`agent-run:`/`agent-check:` + an inline Op); the deterministic `check:` steps are the acceptance checks consumed by `charly check live` / `charly check box`. See `/charly-check:check`. |
| `CheckLevel` | `LabelCheckLevel` (`ai.opencharly.check_level`) | The per-box acceptance-depth rung (`none` / `build` / `noagent` (default) / `agent`) gating how deep `charly check run <bed>` drives acceptance. |
| `Shell` | `LabelShell` | The shell-init manifest in the sections `candy`, `box` and `deploy`. Each entry has an origin, an id, an optional generic body and a map per shell. `CollectShell` (`deploykit/shell_collect.go`) fills `candy` and `box` at build time; `deploy` is always empty. See `/charly-image:layer`. |
| `EnvProvide` / `MCPProvide` | `LabelEnvProvide` / `LabelMCPProvide` | Cross-container discovery: what env vars / MCP servers this image advertises to pod peers. |
| `EnvRequire` / `MCPRequire` | `LabelEnvRequire` / `LabelMCPRequire` | What this image *needs* from peers — validated at `charly config` time. |

## `ai.opencharly.need` — the stack's declared need

`LabelNeed` (`ai.opencharly.need`) carries the deployment stack's declared need (D-HW-1, D-CAP-6).
The BUILD side fills `Generator.CandyNeeds` from the resolved project's `CandyView.Need` (the host
does this in `NewRenderGeneratorFromProject`; the authored `CandyReader` interface is never widened
with resolution data), and `buildBakedMetadata` unions the box's `ResolvedBox.need` with those in
candy-name order into `meta.Need`. The union starts from a COPY of the box's need (`cloneNeed`) so
the gathered label never mutates the shared `Boxes` entry. A key both declare keeps the first
entry — the union is the caller's, and the GRANT resolves a conflict. The deploy side reads the
label back into `BoxMetadata.Need`, and the deploy plugin computes the deployment-side union where
it uses it.

## The derived need's control builds the loader's tree, not a hand-built map

D-NEST-7's parent need is derived from tree position. The loader represents an authored inner
node as a `spec.Member` with `Position: in-substrate` inside its owner's `Deploy.Member` list; it
never inserts the child into the deploy map under a dotted key. `DeriveNestedParentNeeds` walks
that member tree, so a control for it builds the shape the LOADER produces — `Deploy` nodes
carrying `Member` lists — and drives the real entry point (`ProjectResolvedProject`,
`ProjectDeployConfig`). A fixture that puts the child in `map[string]spec.Deploy` under a dotted
key exercises a shape no loader emits: it passes while the product derives nothing. The same rule
binds every fixture that claims what the metadata carries: produce it through the shipped path,
and let the failing-before prove the instrument.

## A read that feeds a save returns the document's own entries

`ProjectDeployConfig` lists the deployments of every imported namespace too, as `ns.name`. A save
writes back what was read, so `LoadDeployConfigViaExecutor` drops the namespaces before it projects
(D-DOC-3: the local document never merges a project into itself). A control for such a reader loads
a document that has an `import:`, saves it, and reads the saved file's top-level keys.

## An imported candy's namespaced name is added only where it is written

`ProjectCandiesScanned` keys an imported candy `<namespace>.<name>` only when a box, a deployment or
a candy writes that name: a set keyed twice validates and lists every imported candy twice. A change
to the fold is validated on a project that imports skill-only candies (`charly box validate`).

## A fetched candy resolves its own names

A candy fetched by reference never enters a project's `import:`, so the scan fix-point resolves its
`<namespace>.<name>` entries itself (`resolveFetchedNames`), through the namespaces of the candy's
document and of its repository's root document (D-REF-6). A change to how references are scanned is
validated by composing such a candy from a project that declares no `import:` of its own.

## `TestCapabilityLabelCompleteness` — the guardrail

`deploykit/capabilities_test.go` enumerates every exported field of `spec.BoxMetadata` and fails naming each one `CapabilityLabelMap` lacks: `spec.BoxMetadata fields without CapabilityLabelMap entry: [Foo]`.

## `LabelService` — structured per-entry service data

Each entry is a `CapabilityService` (`schema/boxmetadata.cue` of the spec module): the process, its environment and order, and every supervision setting, such as `kind`, `events`, `auto_start` and `start_retries`. `charly deploy from-box` rebuilds the deployment from the labels alone, so a names-only label would leave a Kubernetes manifest blind to a service's restart policy or to an event listener.

## Source-less deploy: `charly deploy from-box`

`deploykit.CapabilitiesFromLabels(engine, imageRef)` calls `ExtractMetadata`, which reads an image's labels with the engine's `inspect`, and returns a `*spec.BoxMetadata`. Every consumer after it (deploy target, Kubernetes generator, quadlet generator) reads that value, so a published image deploys with no access to its `charly.yml`.

## Adding a new OCI label — checklist

1. Add the const to the spec module's `spec/label_consts.go` (`LabelFoo = "ai.opencharly.foo"`).
2. Add the field to `BoxMetadata` (the spec module's `schema/boxmetadata.cue`) and regenerate its Go types there.
3. Add the `CapabilityLabelMap` entry: `"Foo": LabelFoo`.
4. Populate it in `WriteLabels` (`deploykit/write_labels.go`), a struct or a list through `writeJSONLabel`, as `LabelService` and `LabelVolume` do.
5. Parse it in `ExtractMetadata` (label read-back at deploy time).
6. `go test ./...` — `TestCapabilityLabelCompleteness` passes.
7. Update `/charly-internals:capabilities` (this skill) with the new entry in the key-labels table.

## See Also

- `/charly-image:image` — user-facing `candy:` image entries (with `base:`/`from:`) in `charly.yml`
- `/charly-image:layer` — user-facing `candy:` authoring, including `service:` which feeds `LabelService`
- `/charly-core:deploy` — `charly deploy add` / `charly deploy from-box` / `charly deploy status` commands
- `/charly-kubernetes:kubernetes` — Kubernetes deploy target that reads `LabelService` to generate Kustomize
- `/charly-check:check` — three-section `LabelDescription` (candy/box/deploy) — same label-contract pattern
- `/charly-build:migrate` — `charly migrate` — emits the schema that populates these labels
- `/charly-internals:go` — Go architecture overview, `LoadUnified`, `parseCandyYAML`
- `/charly-internals:install-plan` — internal IR shared across build and deploy pipelines
