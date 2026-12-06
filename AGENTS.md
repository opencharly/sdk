# AGENTS.md — opencharly/sdk

The OpenCharly plugin SDK (`github.com/opencharly/sdk`): the go-plugin serve
surface (root package `sdk`), the plugin-author helpers (`kit/`), the InstallPlan
step vocabulary (`deploykit/`), the Containerfile render machinery (`buildkit/`),
the container-engine client (`enginekit/`), the unified-config parse
(`loaderkit/`), the agent control plane (`agentkit/`), and the shared VM types
(`vmshared/`). It is a CONSUMER of the separate contract module
**`github.com/opencharly/spec`** (wire/IR/param types, proto, CUE schema source,
fabric primitives) — it does not own or generate them.

The MUST's subject is **`DESIGN.md`** in the umbrella,
[`opencharly/opencharly`](https://github.com/opencharly/opencharly/blob/main/DESIGN.md).
The umbrella's `AGENTS.md` says how to work; DESIGN.md says what must be true when
the work is done — the contract's requirements, its invariants, and the data shapes
every repo shares. **Read it before designing anything**, and treat conformance to
the rulebook with a violation of DESIGN.md as **not a pass**: a rule in the rulebook
and a requirement in DESIGN.md are two halves of one obligation, and when the two
disagree the disagreement is a **defect in one of them** — fix the one that is wrong,
in the open, and say so. `spec/schema/*.cue` is DESIGN.md's machine-readable
projection and `DESIGN.cue` is that projection's schema: where the prose and the CUE
differ, the CUE is what the tooling enforces and the difference is a defect to
resolve, never a licence to pick whichever is convenient.

**Every package here is a RENDERER of a shape DESIGN.md owns.** `deploykit/` renders
InstallPlan steps, `buildkit/` renders a Containerfile, `loaderkit/` parses the
unified config, and `vmshared/` carries the VM types (`kit/`, `enginekit/` and
`agentkit/` the same way). A hand-written shape in the SDK that DESIGN.md does not
define is a **defect, not an implementation detail** — and C6's cutover rule means it
goes when the DESIGN shape lands, not later.

Canonical files:

- `go.mod` — the module (`github.com/opencharly/sdk`) and its pinned
  `require github.com/opencharly/spec`.
- `sdk.go`, `verb.go`, `executor.go`, `channel.go`, `schema.go` — the root-package
  serve/handshake, executor reverse-channel, capability and streaming primitives.
- `kit/`, `deploykit/`, `buildkit/`, `enginekit/`, `loaderkit/`, `agentkit/`,
  `vmshared/` — the per-surface mechanism packages.
- `.github/workflows/ci.yml` — the Go gates (gofmt, vet, test, cross-compile
  matrix for `amd64`, `arm64`, `arm`, `386`).
- `README.md` — user overview only; never agent guidance.

## Load these skills first (C0)

- `/charly-internals:plugin` — the plugin/provider model, the two authoring
  shapes, placement, and this SDK's exported surface.
- `/charly-internals:go` — the schema→spec generation recipe (in the
  `opencharly/spec` module), the CUE single-source rules, and the drift gates.
- `/charly-internals:install-plan` — the deploy wire types (CUE-sourced in
  `spec`, imported here as `spec`) consumed over the reverse channel.

## Build / validate / test

- `go build ./...` and `go test ./...` — the module's Go gates.
- CI (`.github/workflows/ci.yml`) also runs `test -z "$(gofmt -l .)"`,
  `go vet ./...`, **`golangci-lint`** (the version is pinned once, in the reusable
  workflow the `lint` job calls — run the same command locally before a push: its
  `errcheck` arm fails a gate on an unchecked `Close()`), and a cross-compile matrix
  (`GOOS=linux`, `GOARCH` in `amd64`/`arm64`/`arm`/`386`, `CGO_ENABLED=0`).
- The merge gate is the **org-wide** `charly/pr-validator` (required check
  `validate / validate`, defined in `opencharly/.github`); this repo carries no
  per-repo candy gate.

## Modify this repo

- Schema and wire types are NOT here: edit them in `github.com/opencharly/spec`
  (regenerate there, then tag), and bump the `require github.com/opencharly/spec`
  version here to adopt. There is **no `#SchemaVersion` to bump** — that stamp, the
  `charly.yml` `version:` field and the equality gate were deleted by the contract
  module (`opencharly/spec` `v0.2026270.938`); compatibility is enforced
  by unifying the authored document against the CLOSED CUE schema, where an unknown
  or removed field is a hard `field not allowed` error. Follow `/charly-internals:go`
  and the SDK-first landing order in `/charly-internals:git-workflow`.
- This is a reusable MECHANISM library consumed by more than one plugin: keep it
  kind-blind and free of capability code (the placement test in
  `/charly-internals:plugin`).
- Go-module tags follow the sdk scheme
  `v0.<YYYYDDD>.<HHMM with leading zeros stripped>` — NOT the superproject's
  `v<YYYY.DDD.HHMM>` (a semver requirement, not a choice).

## Landing

- PR-only. Every change lands through a pull request; the org-required
  `charly/pr-validator` validates the diff and body and arms native auto-merge on
  PASS. Direct pushes to `main` are blocked.
- History is `git log`: one squash commit per PR, whose message is the PR title and
  body, at its CalVer tag.
- The authoritative rulebook is the umbrella `AGENTS.md` in
  `opencharly/opencharly` and `charly/AGENTS.md` in the charly repo. Do not
  restate its rules here.
