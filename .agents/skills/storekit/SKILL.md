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

**When:** charly or a plugin is to cache anything. **Do:** use the steps under *To cache something*. A cached item is an *entry*: it has a key, and its content is either one file or a directory, called a *tree*. On disk it is an OCI image manifest whose layers are the files (*blobs*), each stored once under the digest of its content. Never make another directory that holds data; only what is still being written stands below `storekit.StagingRoot()`. A *view* holds none: it is a directory of hard links to blobs, for a program that needs real files. Its files are read-only, as those of the store are: a program that writes, such as a machine with its disk, gets a layer or a copy of its own above it. **Done when:** `skopeo copy oci:<cache root>/store:<key> oci:<somewhere>:x` copies the entry (D-STORE-3, D-STORE-6). `storekit.CacheDir()` answers the cache root. Below it stand the store, the views, the staging directory, and two things that are no pattern to copy: the BuildKit daemon of `buildkitdrive`, and the lock files of running builds, which are not those of `LockKey`. The ids are rows of `DESIGN.md` in `opencharly/opencharly`.

### A file from a URL comes through `download`

**When:** charly or a plugin fetches a file over the network. **Do:** call `download.Get(ctx, store, download.Request{URL: …})` of `github.com/opencharly/sdk/download`, which returns the digest of the stored file, and `download.View(store, digest, ".qcow2")` before each use where a program needs a path. Put the digest an author pinned into `SHA256`. Set `Refresh` only for a `--refresh` the user typed. When the stored file is damaged, `Get` returns `download.ErrDamaged`, which tells the user to type `--refresh`: return it, and do not set `Refresh` yourself. Without `Refresh` a stored file is never asked for again. With it, the server is asked again for a file without a pinned digest, and a file that is damaged in the store is downloaded again. **Done when:** a second call sends no request, and a refresh of an unchanged file is answered with `304` (D-STORE-5).

### A built image or disk goes in with `PutArtifact`

**When:** a plugin, such as a driver, hands over an image or a disk as a directory. **Do:** call `err := store.PutArtifact(key, dir)`; the directory may be anywhere. It checks the whole image layout before it stores any of it, and answers `ErrInvalidArtifact` for a directory that is not one whole artifact for one platform. It copies the content, so the directory stays the plugin's to delete. It also makes the entry, with the type `MediaTypeArtifact`: call no `PutEntry`. That entry has no annotations, so who hands over the artifact keeps its name and the key together elsewhere. The first artifact of a key stays: a second `PutArtifact` of the key returns no error and mends damaged files of the same content, but does not put another artifact in its place. To replace it, first delete the entry with all the steps under *To delete an entry*. The entry is a tree, so an engine gets its view as in step 6 below. **Done when:** a second engine starts the image from the view after the plugin's directory is gone (D-PROTO-22).

### Lock the layout, not the runtime path

**When:** publication, index mutation, or blob cleanup touches an OCI layout. **Do:** coordinate the writers on the open layout directory descriptor, with `lockLayout` in `storekit/layout_lock.go`. Publish by doing only the change of the index under that lock, because every writer needs it: read an image before, and hold `Writing`, the shared lock of all who store something, from its first blob until after the change. Both are locks on directories of the layout, so the runtime root does not matter. Cleanup takes the lock `Writing` shares for itself alone, then that of the index, checks reachability and unlinks under them. Write a file that is not whole yet with `writeTemp`, which puts it below the staging directory beside the store. Leave readers lock-free, with `Store.Settled` for what they find damaged while an entry is replaced, and do not write a lock file into the layout (D-STORE-3, D-STORE-7). **Done when:** independent processes sharing one cache and using different runtime roots still contend, and closing the holder lets cleanup proceed. A runtime-root path names a process environment, not the store both processes mutate.

### Check the whole graph before returning a digest

**When:** an archive import or a staged image publishes an OCI index. **Do:** go through `finalizeImage` in `storekit/publication.go`, whose `checkImage` walks the image, which `ImageStore.Add` and `ImageStore.PublishIndex` both use, and which moves the reference in the same write of the index; verify the child manifests, configs and layers by content address before the lock of the index, and under the `Writing` that also covers the storing of the blobs. Hash large blobs in a bounded buffer. Treat cancellation or a missing blob before commit as a failed publication, with no digest and no ref change. **Done when:** the returned digest reopens the exact image and a failed replacement leaves the prior digest reachable. A valid index alone does not make its children available.

## To cache something

These functions lock the index themselves: the last two rules above are for a change of the store itself. You take only the two locks that steps 3 and 4 name.

1. `store, err := storekit.Open()`.
2. `key := storekit.KeyOf("<kind>", inputs...)` makes the key, a digest of its inputs. Give it everything the content depends on, each as a string: a name, an address, a version, the digest of a file. An input you leave out gives somebody the wrong content. The kind is a word of yours, such as `repo` or `build`. The key shows no input, so put what a person should see, such as the name, into `Annotations` in step 4, a map from strings to strings.
3. `e, ok, err := store.LookupEntry(key)`. With `ok`, the content is `e.Payload`, the digest of a file, or `e.Tree`, that of a tree. `store.ReadBlob(e.Payload)` returns the bytes of a file and checks them. The lookup itself reads no content, so it also finds an entry whose file is damaged: when `ReadBlob` fails, go on as if there were no entry. Go on like that also when the lookup returns `storekit.ErrDamaged`: then the files that describe the entry are damaged, and `PutEntry` makes them again. Any other error is one to return. When others may replace the entry meanwhile, as a refresh does, do the lookup and the `ReadBlob` inside one `store.Settled(func() error { … })`, and return the error of either from the function: `Settled` runs it again when the error is `storekit.ErrDamaged` and the index has changed meanwhile, for about 30 seconds, and otherwise returns the error. Neither `LinkBlob` nor `ViewTree` checks content; `store.Intact(digest)` and `store.IntactTree(digest)` do, and read all of it. For a tree that would make each use slow: call `IntactTree` on a refresh, and when a program finds a file damaged.
   When making the content takes long and several processes may need it at once, call `release, err := storekit.LockKey(key, wait)` now and `defer release()`. Then repeat the lookup and the `ReadBlob`, not the `LockKey`: another process may have stored the content, or mended it. Go on to step 4 only if that gives no content either. `wait` is well above the time the work takes for all who may be waiting, because refreshes do it one after the other: `30 * time.Minute` for work of a few minutes. If it runs out, `LockKey` returns an error that names the holder: return it, and do not start the work a second time.
4. Without an entry, make the content, below `storekit.StagingRoot()` if it is files. Then, in a function of its own, call `written, err := store.Writing()` and `defer written()`, store the content and make its entry. No sweep takes the content before `written()`. Do no long work there: a sweep gives up after 30 seconds. `PutArtifact` and `download.Get` do this themselves. `store.PutBlob(bytes)` stores bytes and `store.PutTree(dir, mediaType)` a directory. `store.AddFile(path, "")` moves in a finished file that was written below `storekit.StagingRoot()`, and refuses a link; its second argument is the digest the file must have, if you know one. Each returns a digest and an error. Then call `store.PutEntry(storekit.Entry{Key: key, MediaType: "application/vnd.opencharly.<kind>.v1", Payload: digest})`, or with `Tree` in place of `Payload`. The media type is a name of yours for this kind of content. A time belongs into `Annotations`, never into the content.
5. An entry never expires. When the source can give another answer for the same inputs, such as a query or a branch, keep the first answer until the user types `--refresh`. Then do not use what the lookup finds, but take the lock of step 3 if the work is long: `PutEntry` replaces the entry of the key. Look the digest up before you replace the entry. When the new digest is another one, delete the view of the old one as under *To delete an entry*; when it is the same, the view is still right. An artifact is the exception: `PutArtifact` replaces nothing. Several refreshes at once each do the work, one after the other.
6. For a program that needs files, choose a path below the directory `storekit.CacheSubdir("<kind>")` names, with the digest in it. `store.ViewTree(e.Tree, path)` makes the view of a tree, `store.LinkBlob(e.Payload, path)` that of one file; both make the directories above it. Call it before every use: it is cheap, and it makes a view again that lacks a file or has an outdated one. `ViewTree` makes the views of one directory one after the other. If it has to wait for more than 30 seconds, it returns `storekit.ErrBusy`: return the error.

**To delete an entry,** in this order:

1. Make sure that no program uses its view, such as a machine that runs from it. The store cannot know that; the state of the deployments can.
2. Look the entry up and keep its digest, which the path of the view has.
3. `store.DeleteEntry(key)`, so nobody makes the view again.
4. Delete the view: `storekit.RemoveView(path)` for a tree, `os.Remove(path)` for one file. Leave it when another entry in `store.Entries()` has the same digest.

**To free the space,** `store.UnreferencedBlobs()` lists the blobs no entry has, and `store.RemoveBlob(digest)` removes one and refuses one that an entry needs. A blob that another process is just storing can be in that list too. `RemoveBlob` waits until nobody is between `Writing` and `written()`, and then refuses the blob with `storekit.ErrInUse` if it has an entry now. Go on with the next blob then; the caller of a sweep checks nothing itself. When the manifest of an entry is damaged, both functions return an error with its key: the store cannot tell what the entry needs, so nothing is removed until the entry is made again, as in step 4, or `store.DeleteEntry(key)` is called. When another process stores something for more than 30 seconds, such as a large image, `RemoveBlob` returns `storekit.ErrBusy`: end the sweep and return the error, and the user sweeps again later. The space of a blob is free when its views are deleted too, the view of an entry's earlier content among them.

## To change the store

1. Trace archive and staged image ingestion in `storekit/images.go` and `storekit/publication.go`. Check the GC caller in `storekit/gc.go`. Keep the same two locks for publication and deletion rather than adding an image-specific or plugin-owned lock.
2. Run `go test -mod=readonly -race -count=1 ./storekit -run 'TestLayoutLockCrossRuntime|TestImageAddRejectsIncompleteIndex|TestPublishIndexUsesExactGraph'` from the SDK module. The first expects real subprocess contention across two runtime roots. The second imports an archive without one of its layers: no digest, an error, and the reference still has its previous image. The third publishes a staged image, then one without a layer, then one that is cancelled while it waits for the lock: neither moves the reference.
3. Run `go test -mod=readonly -race -count=1 ./storekit` for the whole package. On a host without a writable default runtime, use an absolute `XDG_RUNTIME_DIR` under the disposable test workspace, an existing directory with mode 0700; leave `CHARLY_RUNTIME_DIR` unset for the package's fallback test. When reporting this gate, say **SDK only: no installed-consumer proof and no mixed-version writer/cleaner guarantee**. The writer and cleaner must be built with the same locking inside the store; test the installed consumer separately.

## When it goes wrong

| Symptom | Cause | The ONE action |
|---|---|---|
| `rm -rf` of a view says "Permission denied" | The directories of a `ViewTree` have no write permission, so that every use has the same files | Delete it with `storekit.RemoveView(path)`, and the view of one file with `os.Remove` |
| `ReadBlob`, or a program that reads a view, finds content that "does not match its content address" | The file of a blob is damaged on disk | Make the content again and store it by the same function, a download by asking the user for `--refresh`: the same content replaces the damaged file, and the next `ViewTree` or `LinkBlob` makes the view again. Content that comes out different gets a new digest, and `PutEntry` gives the key to it; only a different artifact needs the old entry deleted first |
| Two invocations mutate one cache without contending | Their lock identity follows separate runtime roots | Run the cross-runtime subprocess test and make both writers lock the layout descriptor |
| A published digest cannot reopen its image | The finalizer checked the index but did not check all reachable content | Make `checkImage` in `storekit/publication.go` reach that content, and add the case to `TestImageAddRejectsIncompleteIndex` |
| The suite cannot write its runtime directory, where `LockKey` keeps its lock files, on a disposable host | The default runtime or its state fallback is read-only | Set a writable private `XDG_RUNTIME_DIR` for the full suite without setting `CHARLY_RUNTIME_DIR` |

## References

- Use `/charly-internals:xdg` only when choosing or testing root paths.
