package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// Reading a managed repo's files (docs/repo-files.md): GET /v1/repos/{id}/files and
// /v1/repos/{id}/file, with its search, history, last commits and refs, read-only, from
// git's objects at one commit. A controller serves them for its workers through the link (clustercall.go), each in its caller's tenant.
// A file's text is never logged.

// repoFiles answers GET /v1/repos/{id}/files: a directory's entries.
func (s *Server) repoFiles(w http.ResponseWriter, r *http.Request) {
	src, ok := s.filesSource(w, r)
	if !ok {
		return
	}
	out, err := fold.ListFiles(r.Context(), src, r.URL.Query().Get("path"))
	if err != nil {
		filesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// repoFile answers GET /v1/repos/{id}/file: one file's text, or why there is none.
func (s *Server) repoFile(w http.ResponseWriter, r *http.Request) {
	src, ok := s.filesSource(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var out fold.FileRead
	var err error
	if q.Has("offset") || q.Has("limit") || q.Has("max") {
		var win fold.FileWindow
		if win.Offset, win.Limit, win.Max, err = counts(q.Get("offset"), q.Get("limit"), q.Get("max")); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		out, err = fold.ReadFileWindow(r.Context(), src, q.Get("path"), win)
	} else {
		out, err = fold.ReadFile(r.Context(), src, q.Get("path"))
	}
	if err != nil {
		filesError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// repoSearch is GET /v1/repos/{id}/search: the matching lines of the repo's text files
// at the ref or lane (fold.SearchFiles).
func (s *Server) repoSearch(w http.ResponseWriter, r *http.Request) {
	src, ok := s.filesSource(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	_, _, n, err := counts("", "", q.Get("max"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	out, err := fold.SearchFiles(r.Context(), src, fold.SearchQuery{
		Pattern: q.Get("q"), Path: q.Get("path"), Regex: q.Get("regex") == "1", IgnoreCase: q.Get("icase") == "1", Max: n,
	})
	if err != nil {
		filesError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// repoCommits is GET /v1/repos/{id}/commits: the commits that touched a path at the ref
// or lane, newest first (fold.FileLog).
func (s *Server) repoCommits(w http.ResponseWriter, r *http.Request) {
	src, ok := s.filesSource(w, r)
	if !ok {
		return
	}
	_, _, n, err := counts("", "", r.URL.Query().Get("max"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	out, err := fold.FileLog(r.Context(), src, r.URL.Query().Get("path"), n)
	if err != nil {
		filesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// repoLastCommits is GET /v1/repos/{id}/last-commits: the last commit that touched each
// entry of a directory at the ref or lane (fold.LastCommits).
func (s *Server) repoLastCommits(w http.ResponseWriter, r *http.Request) {
	src, ok := s.filesSource(w, r)
	if !ok {
		return
	}
	out, err := fold.LastCommits(r.Context(), src, r.URL.Query().Get("path"))
	if err != nil {
		filesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// repoRefs is GET /v1/repos/{id}/refs: the repo's branches on origin, local branches and
// tags, with the ref and commit the read names (fold.ListRefs).
func (s *Server) repoRefs(w http.ResponseWriter, r *http.Request) {
	src, ok := s.filesSource(w, r)
	if !ok {
		return
	}
	out, err := fold.ListRefs(r.Context(), src)
	if err != nil {
		filesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// counts reads a read's numbers, each "" for 0.
func counts(vals ...string) (int, int, int, error) {
	var n [3]int
	for i, v := range vals {
		if v == "" {
			continue
		}
		x, err := strconv.Atoi(v)
		if err != nil || x < 0 {
			return 0, 0, 0, fmt.Errorf("%q is not a count", v)
		}
		n[i] = x
	}
	return n[0], n[1], n[2], nil
}

// filesSource is the repo, lane and ref a files read names, in the caller's tenant.
func (s *Server) filesSource(w http.ResponseWriter, r *http.Request) (fold.FileSource, bool) {
	ctx := r.Context()
	q := r.URL.Query()
	if _, err := fold.CleanFilePath(q.Get("path")); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return fold.FileSource{}, false
	}
	if err := fold.CheckFileRef(q.Get("ref")); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return fold.FileSource{}, false
	}
	if q.Get("lane") != "" && q.Get("lane_id") != "" {
		writeError(w, http.StatusBadRequest, errors.New("name the lane by lane or lane_id, not both"))
		return fold.FileSource{}, false
	}
	repo, err := s.db(ctx).Repo(ctx, pathID(r))
	if errors.Is(err, store.ErrNotFound) || err == nil && repo.Removed != nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("no repo %d", pathID(r)))
		return fold.FileSource{}, false
	}
	if err != nil {
		s.fail(w, err)
		return fold.FileSource{}, false
	}
	lane, err := s.filesLane(ctx, repo, q.Get("lane"), q.Get("lane_id"))
	if err != nil {
		filesError(w, err)
		return fold.FileSource{}, false
	}
	src, err := fold.FilesAt(ctx, repo, lane, q.Get("ref"), s.cfgFor(ctx).Profile(repo.Name).BaseBranch)
	if err != nil {
		filesError(w, err)
		return fold.FileSource{}, false
	}
	return src, true
}

// filesLane is the lane a read names, by name or id, in the repo; nil when it names none.
func (s *Server) filesLane(ctx context.Context, repo store.Repo, name, id string) (*store.Lane, error) {
	switch {
	case id != "":
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: no lane %s", fold.ErrNoFile, id)
		}
		l, err := s.db(ctx).Lane(ctx, n)
		if errors.Is(err, store.ErrNotFound) || err == nil && l.RepoID != repo.ID {
			return nil, fmt.Errorf("%w: no lane %d in %s", fold.ErrNoFile, n, repo.Name)
		}
		return &l, err
	case name != "":
		ls, err := s.db(ctx).Lanes(ctx, repo.ID)
		if err != nil {
			return nil, err
		}
		for i := range ls {
			if ls[i].Name == name {
				return &ls[i], nil
			}
		}
		return nil, fmt.Errorf("%w: no open lane %s in %s", fold.ErrNoFile, name, repo.Name)
	}
	return nil, nil
}

// filesError answers a files read's failure: a path or ref not there is 404, a read the
// caller must change 400, anything else 500. Only the error's words are sent; git's
// stderr in them is redacted, and no file's text is ever in one.
func filesError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fold.ErrNoFile):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, fold.ErrRefused):
		writeError(w, http.StatusBadRequest, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}
