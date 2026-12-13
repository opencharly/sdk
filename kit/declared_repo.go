package kit

import "strings"

// DeclaredRepoPath is the repository path a reference's `repo` names (D-REF-3): `owner/name` is on
// GitHub, and `host/owner/name` already carries its host.
func DeclaredRepoPath(repo string) string {
	if strings.Count(repo, "/") == 1 {
		return "github.com/" + repo
	}
	return repo
}
