# The labels whose name does not say what they hold

`CapabilityLabelMap` (`deploykit/capabilities.go`) is the whole list, one entry for every field of
`spec.BoxMetadata`; the consts are in the spec module's `spec/label_consts.go`.

| Field | Label | What it holds |
|---|---|---|
| `Box` | `ai.opencharly.box` | The box's name. Its presence tells a charly image from another. |
| `Version` | `ai.opencharly.version` | Read, never written: the local-image resolver orders by it when an image has one, else by the `:<calver>` build tag. |
| `CandyVersion` | `ai.opencharly.candy_version` | The tag the candy was fetched at, set by the loader (`loaderkit/scan_orchestrate.go`). |
| `Init` | `ai.opencharly.init` | The init system's name. |
| `InitDef` | `ai.opencharly.init_def` | `entrypoint`, `fallback_entrypoint`, `management_tool`, `management_commands`: the only source of the container's entrypoint (`kit.ResolveEntrypointFromMeta`) and of service management in it. |
| `ServiceNames` | the label the init names (`meta.InitLabelKey`) | The names of that init's services. The map lists the field under `LabelInit`, because its own label's name depends on the init. |
| `Service` | `ai.opencharly.service` | A JSON array of `CapabilityService`: each process, its environment and order, and every supervision setting, such as `kind`, `events`, `auto_start` and `start_retries`. |
| `Description` | `ai.opencharly.description` | A `LabelDescriptionSet` in the sections `candy`, `box` and `deploy`. Each entry has a description and a plan; the plan's `check:` steps are what `charly check box` and `charly check live` run. |
| `CheckLevel` | `ai.opencharly.check_level` | How deep `charly check run` drives acceptance: `none`, `build`, `noagent` (the default) or `agent`. |
| `Shell` | `ai.opencharly.shell` | The shell-init manifest. `CollectShell` (`deploykit/shell_collect.go`) fills its sections `candy` and `box`; `deploy` stays empty. |
| `Need` | `ai.opencharly.need` | The stack's declared need (D-HW-1, D-CAP-6). The deploy plugin adds the deployment's own. |
| `EnvProvide`, `MCPProvide` | `ai.opencharly.env_provide`, `ai.opencharly.mcp_provide` | What the image offers the other members of its pod. |
| `EnvRequire`, `MCPRequire` | `ai.opencharly.env_require`, `ai.opencharly.mcp_require` | What the image needs from them; `charly config` checks it. |
