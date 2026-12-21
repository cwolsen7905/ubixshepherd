package client

import (
	"context"
	"net/http"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/fold"
)

// RepoFiles lists a directory of a managed repo, read-only.
func (c *Client) RepoFiles(ctx context.Context, repoID int64, q api.FilesQuery) (fold.FileList, error) {
	var out fold.FileList
	return out, c.do(ctx, http.MethodGet, api.PathRepoFiles(repoID, api.RepoFilesSuffix, q), nil, &out)
}

// RepoFile reads one file of a managed repo, read-only.
func (c *Client) RepoFile(ctx context.Context, repoID int64, q api.FilesQuery) (fold.FileRead, error) {
	var out fold.FileRead
	return out, c.do(ctx, http.MethodGet, api.PathRepoFiles(repoID, api.RepoFileSuffix, q), nil, &out)
}

// RepoSearch finds the lines of a managed repo's text files that match, read-only.
func (c *Client) RepoSearch(ctx context.Context, repoID int64, q api.FilesQuery) (fold.FileSearch, error) {
	var out fold.FileSearch
	return out, c.do(ctx, http.MethodGet, api.PathRepoFiles(repoID, api.RepoSearchSuffix, q), nil, &out)
}
