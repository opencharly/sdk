package kit

import "github.com/opencharly/spec/spec"

// refs_downloader.go — the remote-repo FETCH BACKEND: the spec.RefsDownloader interface, aliased
// here as kit.RefsDownloader, and its one implementation, DefaultDownloader. The backend turns a
// (repoPath, version) into a populated local cache tree. The fetch ORCHESTRATION (local-override
// resolution, cache-hit short-circuit, and the post-fetch schema auto-migration) is
// sdk/loaderkit.EnsureRepoDownloaded, reached through the ProjectLoader seam; the host supplies
// only the registry-touching legs (the migrate-command dispatch) as spec.RefsCollectSeams
// callbacks.
type RefsDownloader = spec.RefsDownloader

// DefaultDownloader is the built-in git fetch backend — it delegates to DownloadRepo (git clone into
// the cache). It is the one remote-repo FETCH BACKEND: no plugin serves a different one. Stays in
// kit (real git-clone I/O, not a pure seam contract).
type DefaultDownloader struct{}

// Download implements RefsDownloader via the git DownloadRepo primitive.
func (DefaultDownloader) Download(repoPath, version string) (string, error) {
	return DownloadRepo(repoPath, version)
}
