package api

import (
	"fmt"
	"net/url"
)

// Reading a managed repo's files, read-only (docs/repo-files.md). Both take the query
// path (repo-relative, "" the root), ref (a branch, tag or commit; default the repo's
// base branch as of its last fetch, or a lane's HEAD) and lane or lane_id (read that
// lane's worktree). A controller serves both for its workers through the link.
const (
	// RepoFilesSuffix is GET /v1/repos/{id}/files: a directory's entries (fold.FileList).
	RepoFilesSuffix = "/files"
	// RepoFileSuffix is GET /v1/repos/{id}/file: one file's text (fold.FileRead).
	RepoFileSuffix = "/file"
)

// FilesQuery is what a files or file read asks for.
type FilesQuery struct {
	Path, Ref, Lane string
}

// PathRepoFiles is the path of a files read (suffix RepoFilesSuffix or RepoFileSuffix).
func PathRepoFiles(repoID int64, suffix string, q FilesQuery) string {
	v := url.Values{}
	for k, s := range map[string]string{"path": q.Path, "ref": q.Ref, "lane": q.Lane} {
		if s != "" {
			v.Set(k, s)
		}
	}
	p := fmt.Sprintf("%s/%d%s", PathRepos, repoID, suffix)
	if len(v) > 0 {
		p += "?" + v.Encode()
	}
	return p
}
