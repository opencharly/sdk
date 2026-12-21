# Cold-reader tasks — capabilities

## You add the field `Foo` to the image contract
**Must:** in one spec release the const, the CUE field with its Go types, and the read in `ExtractMetadata`; pin it; the `CapabilityLabelMap` entry; `WriteLabels`; `go test ./deploykit/`; a built box whose label is read back; a row in `references/labels.md` only when the name does not say what it holds.
**Must not:** edit the generated `BoxMetadata` type; stop at the map entry.

## An image names an init, has no `ai.opencharly.init_def` label, and you deploy it
**Must:** expect a container that only sleeps and service commands that fail naming the rebuild; rebuild the image.
**Must not:** assume supervisord or systemd; add a fallback.

## You need one raw label of a built image, and to know when it is absent
**Must:** `charly box labels <ref> --format <key>`; a non-zero exit means absent.
**Must not:** call `podman inspect`.

## A Kubernetes manifest is generated from a published image without its repository
**Must:** read `deploykit.CapabilitiesFromLabels`; use its `Service` entries, which carry the supervision settings.
**Must not:** use `ServiceNames`; fetch the repository.

## Your test puts an inner deployment into the deploy map under a dotted key, and it passes
**Must:** rebuild the fixture as `Deploy` nodes with `Member` lists and drive the real entry points; see it fail without the change.
**Must not:** keep the fixture because it is green.

## Your new reader of the local document feeds a save
**Must:** return the document's own entries only, without imported namespaces; prove it by loading a document with an `import:`, saving it and reading its top-level keys.
**Must not:** save what `ProjectDeployConfig` lists for every namespace.
