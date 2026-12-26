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

**When:** charly or a plugin is to cache anything. **Do:** use the steps under *To cache something*. A cached item is an *entry*: it has a key, and its content is either one file or a directory, called a *tree*. On disk it is an OCI image manifest whose layers are the files (*blobs*), each stored once under the digest of its content. Never make another directory that holds data. A *view* holds none: it is a directory of hard links to blobs, for a program that needs real files. Its files are read-only, as those of the store are: a program that writes, such as a machine with its disk, gets a layer or a copy of its own above it. **Done when:** `skopeo copy oci:<cache root>/store:<key> oci:<somewhere>:x` copies the entry (D-STORE-3, D-STORE-6). The ids are rows of `DESIGN.md` in `opencharly/opencharly`.

### A file from a URL comes through `download`

**When:** charly or a plugin fetches a file over the network. **Do:** call `download.Get(ctx, store, download.Request{URL: …})` of `github.com/opencharly/sdk/download`, which returns the digest of the stored file, and `download.View(store, digest, ".qcow2")` where a program needs a path. Put the digest an author pinned into `SHA256`. Set `Refresh` only for a `--refresh` the user typed. Without it a stored file is never asked for again. With it, the server is asked again for a file without a pinned digest, and a file that is damaged in the store is downloaded again. **Done when:** a second call sends no request, and a refresh of an unchanged file is answered with `304` (D-STORE-5).

### A built image or disk goes in with `PutArtifact`

**When:** a plugin, such as a driver, hands over an image or a disk as a directory. **Do:** call `store.PutArtifact(key, dir)`. It checks the whole image layout before it stores any of it, and answers `ErrInvalidArtifact` for a directory that is not one whole artifact for one platform. The entry is a tree like any other, so an engine gets a view of it. **Done when:** a second engine starts the image from the view after the plugin's directory is gone (D-PROTO-22).

### Lock the layout, not the runtime path

**When:** publication, index mutation, or blob cleanup touches an OCI layout. **Do:** coordinate the writers on the open layout directory descriptor. Keep graph verification and the index commit under that one lock; cleanup checks reachability and unlinks under it. Leave readers lock-free and do not write a lock file into the layout (D-STORE-3, D-STORE-7). **Done when:** independent processes sharing one cache and using different runtime roots still contend, and closing the holder lets cleanup proceed. A runtime-root path names a process environment, not the store both processes mutate.

### Check the whole graph before returning a digest

**When:** an archive import or a staged image publishes an OCI index. **Do:** use the image store's common finalizer and existing ref merge; verify the child manifests, configs and layers by content address before committing the index. Hash large blobs in a bounded buffer. Treat cancellation or a missing blob before commit as a failed publication, with no digest and no ref change. **Done when:** the returned digest reopens the exact image and a failed replacement leaves the prior digest reachable. A valid index alone does not make its children available.

## To cache something

1. `store, err := storekit.Open()`.
2. Make the key from everything the content depends on: `<kind>/<name>@<digest of the inputs>`. The kind is a word of yours, such as `repo` or `build`. An input you leave out gives somebody the wrong content.
3. `e, ok, err := store.LookupEntry(key)`. With `ok`, the content is `e.Payload`, the digest of a file, or `e.Tree`, that of a tree. An entry never expires: other inputs make another key.
4. Otherwise make the content and store it. `store.PutBlob(bytes)` stores bytes, `store.AddFile(path, "")` moves a finished file in, and `store.PutTree(dir, mediaType)` stores a directory. Each returns a digest. Then call `store.PutEntry(storekit.Entry{Key: key, MediaType: …, Payload: digest})`, or with `Tree` in place of `Payload`. A time belongs into `Annotations`, never into the content.
5. For a program that needs files, choose a path below the directory `storekit.CacheSubdir("<kind>")` gives, with the digest in it. `store.ViewTree(e.Tree, path)` makes the view of a tree, `store.LinkBlob(e.Payload, path)` that of one file. Call it before every use: it is cheap, and it makes a view again that lacks a file or has an outdated one.
6. To delete an entry, call `store.DeleteEntry(key)` first and then delete its view, so nobody makes the view again. Blobs no entry has any more are found by `store.UnreferencedBlobs()` and removed one by one with `store.RemoveBlob(digest)`, which refuses one an entry needs. Content that is stored and has no entry yet is among them: if a sweep takes it, the `PutEntry` of the other process fails with "is not in the store", and nothing is damaged. So sweep when nothing else is being stored. A program that still uses a view needs it, so ask first whether one runs.

These functions take the lock they need. The two rules on locking and checking above are for a change of the store itself.

## To change the store

1. Trace archive and staged image ingestion in `storekit/images.go` and `storekit/publication.go`. Check the GC caller in `storekit/gc.go`. Keep the same writer lock for publication and deletion rather than adding an image-specific or plugin-owned lock.
2. Run `go test -mod=readonly -race -count=1 ./storekit -run 'TestLayoutLockCrossRuntime|TestImageAddRejectsIncompleteIndex|TestPublishIndexUsesExactGraph'` from the SDK module. Expect real subprocess contention across two runtime roots, no digest from the broken archive, and exact digest recovery for the staged image.
3. Run `go test -mod=readonly -race -count=1 ./storekit` for the whole package. On a host without a writable default runtime, use an absolute private `XDG_RUNTIME_DIR` under the disposable test workspace; leave `CHARLY_RUNTIME_DIR` unset for the package's fallback test. When reporting this gate, say **SDK only: no installed-consumer proof and no mixed-version writer/cleaner guarantee**. The writer and cleaner must use the same locking protocol; test the installed consumer separately.

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `rm -rf` of a view says "Permission denied" | Nobody can write into the directories of a `ViewTree`, so that every use has the same files | Delete it with `storekit.RemoveView(path)`, and the view of one file with `os.Remove` |
| Reading an entry says "does not match its content address" | The file of a blob is damaged on disk | Store the same content again, by the same function or with `--refresh`: the store replaces the damaged file, and the next `ViewTree` or `LinkBlob` makes the view again |
| Two invocations mutate one cache without contending | Their lock identity follows separate runtime roots | Run the cross-runtime subprocess test and make both writers lock the layout descriptor |
| A published digest cannot reopen its image | The finalizer checked the index but did not check all reachable content | Run the incomplete-index test against the shared finalizer before returning success |
| The suite fails to create its runtime lock directory on a disposable host | The default runtime or its state fallback is read-only | Set a writable private `XDG_RUNTIME_DIR` for the full suite without setting `CHARLY_RUNTIME_DIR` |

## References

- Use `/charly-internals:xdg` only when choosing or testing root paths.
