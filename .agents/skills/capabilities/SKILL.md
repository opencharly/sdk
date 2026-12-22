---
name: capabilities
description: |-
  OCI label contract, the BoxMetadata type, CapabilityLabelMap completeness, LabelService round-trip, source-less deploy via `charly deploy from-box`, or adding an OCI label. Use before any of those.
---

# capabilities — what an image says about itself in its labels

## When to load

Before you add, change or read an `ai.opencharly.*` image label, a field of `spec.BoxMetadata`, or the
code that projects a project or the local document into them.

## Rules

1. **One type is the contract: `spec.BoxMetadata`.** It is generated from CUE in the spec module, never
   edited here. A field of it is part of the contract, so it has an entry in `CapabilityLabelMap`.
2. **A label is generic data** (D-LAW-3): any consumer reads it by key, and no consumer imports a kind's
   own type to interpret it. A new capability adds a label, never a branch per kind.
3. **A label carries everything its consumer needs.** `charly deploy from-box` rebuilds a deployment from the
   labels alone, so a list of names where a consumer needs settings loses them: `LabelService` carries every
   supervision setting of each service.
4. **A missing label a consumer needs is never guessed** (D-LAW-5): the image is rebuilt. An image that names an init and has no
   `ai.opencharly.init_def` gets no assumed init system: its container only sleeps, and every service command
   fails naming the rebuild.
5. **The gathered need never changes its source.** `buildBakedMetadata` unions the box's need with those of
   its candies in install order (a candy after the ones it requires), and `unionNeed` writes to neither of its
   arguments; of a key that two of them declare, the first entry stays. The box is the shared entry of every other build in the process.
6. **A read that feeds a save returns the document's own entries** (D-DOC-3). `ProjectDeployConfig` also lists
   the deployments of imported namespaces, as `ns.name`; `LoadDeployConfigViaExecutor` drops those first,
   because a save writes back what was read.
7. **A fixture is built through the shipped path and seen to fail first.** What the loader never emits, or a test
   never seen red without the change, proves nothing: an inner deployment is a `spec.Member` with `Position: in-substrate` in its owner's `Deploy.Member`, never a dotted key.
8. **An imported candy's `<namespace>.<name>` is added only where a node writes it.** A set keyed twice
   validates and lists each imported candy twice.
9. **A fetched candy resolves its own names** (D-REF-6): `resolveFetchedNames` uses the namespaces of its own
   document and of its repository's root document, never the project's.

## The procedure

**Add a label**

1. In the spec module: the const in `spec/label_consts.go` (`LabelFoo = "ai.opencharly.foo"`), the field in
   `schema/boxmetadata.cue` with its Go types regenerated, and the read in `ExtractMetadata`
   (`container/box_metadata_coneb.go`). Release it once and pin the tag here.
2. Add `"Foo": spec.LabelFoo` to `CapabilityLabelMap` (`deploykit/capabilities.go`).
3. Write it in `WriteLabels` (`deploykit/write_labels.go`), a struct or a list through `writeJSONLabel`.
4. Run `go test ./deploykit/`: `TestCapabilityLabelCompleteness` passes when every field has its entry.
5. Build a box that has the value and read the label back (below).
6. Add a row to `references/labels.md` when the name does not say what the label holds.

**Read the labels of an image**

```sh
charly box labels <ref>                  # the whole contract, sorted; --all adds other labels
charly box labels <ref> --format <key>   # one raw value; a non-zero exit when it is absent
```

In Go, `deploykit.CapabilitiesFromLabels(engine, imageRef)` calls `ExtractMetadata` and returns the
`*spec.BoxMetadata` every deploy target and generator reads. No repository and no `charly.yml` is needed. Take the
services from its `Service` entries, which carry their settings; `ServiceNames` holds names only.

**Change how names or needs are projected**

| You change | Prove it on |
|---|---|
| a need derived from tree position (`DeriveNestedParentNeeds`, D-NEST-7) | `Deploy` nodes with `Member` lists, through `ProjectResolvedProject` and `ProjectDeployConfig` |
| a reader that feeds a save | a document with an `import:`: load it, save it, read the saved file's top-level keys |
| `ProjectCandiesScanned` | `charly box validate` on a project that imports candies holding only skills |
| how references are scanned | a fetched candy composed by a project that declares no `import:` |

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `spec.BoxMetadata fields without CapabilityLabelMap entry: [Foo]` | Step 2 is missing | Add the map entry |
| The container runs and none of its services do, or a service command fails naming `init_def` | The image names an init and has no `init_def` label | Rebuild the image |
| A value is in the image and empty after the read | `ExtractMetadata` does not read its label | Add the read in the spec module (step 1) |
| A test passes and the product derives nothing | The fixture has a shape no loader emits | Build it through the shipped path, and see it fail without the change (rule 7) |
| The saved local document holds an imported project's deployments | The reader projected the namespaces | Drop them before the projection (rule 6) |
| Each imported candy is listed twice | The set is keyed by its plain and its namespaced name | Rule 8 |

## References

- `references/labels.md` — what the labels hold that a name alone does not say; load it at step 3, or when you read a label.
