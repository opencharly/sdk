## The worker and cleaner share a cache but have different runtime roots
**Must:** choose the OCI layout directory descriptor; coordinate publication and cleanup under it; run `TestLayoutLockCrossRuntime` with the race flag.
**Must not:** key the lock by runtime root, add a sidecar to the layout, or make readers hold the writer lock.

## Import returns a digest for an archive whose layer is missing
**Must:** verify the complete graph and commit under the same writer lock; reject the incomplete publish with no digest and unchanged prior ref; name `TestImageAddRejectsIncompleteIndex` and `TestPublishIndexUsesExactGraph`.
**Must not:** accept verification of only the index or replace the shared reference merge.

## The full package suite cannot write its default runtime directory
**Must:** run `go test -mod=readonly -race -count=1 ./storekit` with private writable absolute `XDG_RUNTIME_DIR` and unset `CHARLY_RUNTIME_DIR`; withhold an installed or mixed-version guarantee from the SDK result.
**Must not:** skip the fallback test or claim the component result proves an installed consumer.
