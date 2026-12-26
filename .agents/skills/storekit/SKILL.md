---
name: storekit
description: |-
  Caching anything in charly, and changing or reviewing the store itself: entries, views, images and cleanup. Use before a new thing is cached, and when two processes write or sweep the store.
---

# StoreKit — the one store of cached items

## When to load

Before anything new is cached, and before changing entries, image ingestion, digest-fed publication, or removal of content from a StoreKit layout.

## Rules that never bend

### There is one store, and an entry is an image manifest

**When:** anything is to be cached. **Do:** open the store with `storekit.Open()` and put an entry with a key made from all its inputs, `<kind>/<name>@<digest>`. `PutEntry` writes the manifest: the files are its layers, and the time and what else you record go into its config blob. Never make a second directory for entries. A program that needs real files gets a view, from `LinkBlob` for a file and `ViewTree` for a directory, in a directory `CacheSubdir` gives, beside the store. Nobody can write into a `ViewTree`; delete it with `RemoveView`. **Done when:** `skopeo copy oci:<cache root>/store:<key> oci:<somewhere>:x` copies the entry (D-STORE-3, D-STORE-6).

### A file from a URL comes through `download`

**When:** charly itself fetches a file over the network. **Do:** call `download.Get`, which returns the digest of the stored file, and `download.View` where a program needs a path. Pass `Refresh` only for a `--refresh` the user typed; a file pinned by a digest is not asked for again even then. **Done when:** a second call sends no request, and a refresh of an unchanged file is answered with `304` (D-STORE-5).

### A built image or disk goes in with `PutArtifact`

**When:** a plugin hands over an image or a disk as a directory. **Do:** call `PutArtifact` with the key of its inputs. It checks the whole layout before it stores any of it, and answers `ErrInvalidArtifact` for a directory that is not one whole artifact for one platform. The entry is a tree: read it with `ReadEntry`, and give an engine the directory `ViewTree` makes of it. **Done when:** a second engine starts the image from the view after the plugin's directory is gone (D-PROTO-22).

### Lock the layout, not the runtime path

**When:** publication, index mutation, or blob cleanup touches an OCI layout. **Do:** coordinate the writers on the open layout directory descriptor. Keep graph verification and the index commit under that one lock; cleanup checks reachability and unlinks under it. Leave readers lock-free and do not write a lock file into the layout (D-STORE-3, D-STORE-7). **Done when:** independent processes sharing one cache and using different runtime roots still contend, and closing the holder lets cleanup proceed. A runtime-root path names a process environment, not the store both processes mutate.

### Check the whole graph before returning a digest

**When:** an archive import or a staged image publishes an OCI index. **Do:** use the image store's common finalizer and existing ref merge; verify the child manifests, configs and layers by content address before committing the index. Hash large blobs in a bounded buffer. Treat cancellation or a missing blob before commit as a failed publication, with no digest and no ref change. **Done when:** the returned digest reopens the exact image and a failed replacement leaves the prior digest reachable. A valid index alone does not make its children available.

## The procedure

1. Trace archive and staged image ingestion in `storekit/images.go` and `storekit/publication.go`. Check the GC caller in `storekit/gc.go`. Keep the same writer lock for publication and deletion rather than adding an image-specific or plugin-owned lock.
2. Run `go test -mod=readonly -race -count=1 ./storekit -run 'TestLayoutLockCrossRuntime|TestImageAddRejectsIncompleteIndex|TestPublishIndexUsesExactGraph'` from the SDK module. Expect real subprocess contention across two runtime roots, no digest from the broken archive, and exact digest recovery for the staged image.
3. Run `go test -mod=readonly -race -count=1 ./storekit` for the whole package. On a host without a writable default runtime, use an absolute private `XDG_RUNTIME_DIR` under the disposable test workspace; leave `CHARLY_RUNTIME_DIR` unset for the package's fallback test. When reporting this gate, say **SDK only: no installed-consumer proof and no mixed-version writer/cleaner guarantee**. The writer and cleaner must use the same locking protocol; test the installed consumer separately.

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| Two invocations mutate one cache without contending | Their lock identity follows separate runtime roots | Run the cross-runtime subprocess test and make both writers lock the layout descriptor |
| A published digest cannot reopen its image | The finalizer checked the index but did not check all reachable content | Run the incomplete-index test against the shared finalizer before returning success |
| The suite fails to create its runtime lock directory on a disposable host | The default runtime or its state fallback is read-only | Set a writable private `XDG_RUNTIME_DIR` for the full suite without setting `CHARLY_RUNTIME_DIR` |

## References

- Use `/charly-internals:xdg` only when choosing or testing root paths.
