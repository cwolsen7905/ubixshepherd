package api

import (
	"fmt"
	"net/url"
	"strconv"
)

// Reading a managed repo's files, read-only (docs/repo-files.md). Both take the query
// path (repo-relative, "" the root), ref (a branch, tag or commit; default the repo's
// base branch as of its last fetch, or a lane's HEAD) and lane or lane_id (read that
// lane's worktree). A controller serves both for its workers through the link.
const (
	// RepoFilesSuffix is GET /v1/repos/{id}/files: a directory's entries (fold.FileList).
	RepoFilesSuffix = "/files"
	// RepoFileSuffix is GET /v1/repos/{id}/file: one file's text (fold.FileRead). With
	// offset, limit or max it is a part of the file (fold.ReadFileWindow): lines from
	// offset (1-based), at most limit of them and max bytes.
	RepoFileSuffix = "/file"
	// RepoSearchSuffix is GET /v1/repos/{id}/search: the lines of the repo's text files
	// that match q (fold.FileSearch), under path, a fixed string unless regex=1, any case
	// with icase=1, at most max of them.
	RepoSearchSuffix = "/search"
	// RepoCommitsSuffix is GET /v1/repos/{id}/commits: the commits that touched path
	// (fold.FileHistory), newest first, at most max of them.
	RepoCommitsSuffix = "/commits"
	// RepoLastCommitsSuffix is GET /v1/repos/{id}/last-commits: the last commit that
	// touched each entry of the directory path (fold.DirCommits).
	RepoLastCommitsSuffix = "/last-commits"
	// RepoRefsSuffix is GET /v1/repos/{id}/refs: the branches and tags a read can name
	// (fold.RefList).
	RepoRefsSuffix = "/refs"
)

// FilesQuery is what a files, file or search read asks for: Offset, Limit and Max are a
// file read's window, and a search's Max; Pattern, Regex and IgnoreCase a search's.
type FilesQuery struct {
	Path, Ref, Lane    string
	Offset, Limit, Max int
	Pattern            string
	Regex, IgnoreCase  bool
}

// PathRepoFiles is the path of a files read (suffix RepoFilesSuffix, RepoFileSuffix,
// RepoSearchSuffix, RepoCommitsSuffix, RepoLastCommitsSuffix or RepoRefsSuffix).
func PathRepoFiles(repoID int64, suffix string, q FilesQuery) string {
	v := url.Values{}
	for k, s := range map[string]string{"path": q.Path, "ref": q.Ref, "lane": q.Lane, "q": q.Pattern} {
		if s != "" {
			v.Set(k, s)
		}
	}
	for k, n := range map[string]int{"offset": q.Offset, "limit": q.Limit, "max": q.Max} {
		if n != 0 {
			v.Set(k, strconv.Itoa(n))
		}
	}
	for k, b := range map[string]bool{"regex": q.Regex, "icase": q.IgnoreCase} {
		if b {
			v.Set(k, "1")
		}
	}
	p := fmt.Sprintf("%s/%d%s", PathRepos, repoID, suffix)
	if len(v) > 0 {
		p += "?" + v.Encode()
	}
	return p
}
