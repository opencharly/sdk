## A new command caches the answer of a slow query, and an outside program needs the answer as a file
**Must:** open the store with `storekit.Open()`; store the answer and put its entry with `PutEntry`, under a key of all inputs, between `Writing` and its release; give the program a view beside the store with `LinkBlob` or `ViewTree` in a directory of `CacheSubdir`; record the time in the entry's annotations.
**Must not:** make another cache directory for entries, put the view into the store, or put a time into the content.

## A plugin's disk image is at a URL without a digest, and the user complains that each run asks the server
**Must:** fetch it with `download.Get` and hand out `download.View`; set `Refresh` only when the user typed `--refresh`; check that a second call sends no request.
**Must not:** write another downloader, add an expiry time, or delete the entry in order to refresh it.

## The worker and cleaner share a cache but have different runtime roots, and the cleaner lists a blob the worker is just storing
**Must:** choose the OCI layout directory descriptor; coordinate publication and cleanup under it; run `TestLayoutLockCrossRuntime` with the race flag. Call `RemoveBlob` for each blob and rely on it: it waits for the writers, and refuses a blob that has its entry by then. End the sweep and return the error at `ErrBusy`.
**Must not:** key the lock by runtime root, add a sidecar to the layout, make readers hold the writer lock, or add a check or a delay of its own to the cleaner.

## Import returns a digest for an archive whose layer is missing
**Must:** verify the complete graph before the lock of the index and hold `Writing` from the first blob until after the commit; reject the incomplete publish with no digest and unchanged prior ref; name `TestImageAddRejectsIncompleteIndex` and `TestPublishIndexUsesExactGraph`.
**Must not:** accept verification of only the index or write the reference in another change of the index than the image.

## The full package suite cannot write its default runtime directory
**Must:** run `go test -mod=readonly -race -count=1 ./storekit` with private writable absolute `XDG_RUNTIME_DIR` and unset `CHARLY_RUNTIME_DIR`; withhold an installed or mixed-version guarantee from the SDK result.
**Must not:** skip the fallback test or claim the component result proves an installed consumer.

## A driver hands over an image as a directory, and an engine has to start it later
**Must:** call `PutArtifact` with the key of the inputs; treat `ErrInvalidArtifact` as a fault of the directory; give the engine a `ViewTree` of the entry's tree; delete the entry before the view.
**Must not:** pack the directory into an archive, or point the engine at the driver's directory or at the store.

## Reading a cached file says that it does not match its content address
**Must:** store the same content again, or refresh it, and then make the view again.
**Must not:** delete the store, or change the stored file by hand.

## Several commands start at once, and each needs the same content that takes ten minutes to make
**Must:** take `storekit.LockKey` with the key, look the key up again under the lock, make the content only without an entry, and release after `PutEntry`; give a `wait` that is longer than the work.
**Must not:** hold the lock for a lookup that finds the entry, put a lock file into the store, or poll for the entry.
