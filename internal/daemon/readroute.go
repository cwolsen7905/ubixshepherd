package daemon

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/workspace"
)

// Which worker a read of a repo's files goes to, when more than one online worker holds
// the repo (docs/repo-files.md#which-worker). One rule, for the web UI and the desk alike:
//
//   - a lane's files come from the worker the lane is on;
//   - a worker the caller names is used when it is online with the repo;
//   - else the repo's primary worker (repos.<name>.primary_worker, else
//     cluster.primary_worker, in the caller's tenant's settings) when it is online with it;
//   - else the online worker whose last fetch of the repo is the most recent, then by name.

// readHolder is an online worker of the tenant holding the repo, as its report names it.
type readHolder struct {
	worker  string
	repo    api.LinkRepo
	primary bool
}

// readHolders are the online workers in the tenant that hold the repo at origin, or, when
// origin is "", the repo named name; with the origin they were matched on. A name two
// different origins answer to is refused: the caller names the origin.
func (s *Server) readHolders(ctx context.Context, tenant int64, origin, name string) ([]readHolder, string, error) {
	ms := s.workerStore()
	if ms == nil || !s.LiveConfig().Cluster.IsController() {
		return nil, "", errNoRoute{http.StatusNotFound, "this daemon is not a controller, so it has no workers to read from"}
	}
	list, err := ms.Workers(ctx)
	if err != nil {
		return nil, "", err
	}
	var out []readHolder
	origins := map[string]bool{}
	for _, m := range list {
		if s.workerTenant(ctx, m.Name) != tenantOrDefault(tenant) {
			continue
		}
		s.cluster.mu.Lock()
		var repos []api.LinkRepo
		if l := s.cluster.links[m.Name]; l != nil {
			repos = slices.Clone(l.repos)
		}
		s.cluster.mu.Unlock()
		for _, r := range repos {
			if origin != "" && r.Origin == origin || origin == "" && r.Name == name {
				out = append(out, readHolder{worker: m.Name, repo: r})
				origins[r.Origin] = true
				break
			}
		}
	}
	if len(origins) > 1 {
		return nil, "", errNoRoute{http.StatusConflict, fmt.Sprintf("workers have more than one repo named %s, with different origins: name the origin", name)}
	}
	for o := range origins {
		origin = o
	}
	return out, origin, nil
}

// routeRead chooses the worker a read of a repo's files goes to, by the repo's origin or,
// without one, its name on the workers. lane names a lane, whose own worker serves it;
// pinned a worker the caller chose. The answer lists every online holder, the chosen first.
func (s *Server) routeRead(ctx context.Context, origin, name, lane, pinned string) (api.WorkerRoute, error) {
	tenant := principalOf(ctx).tenant
	if origin != "" {
		if origin = workspace.NormalizeRemote(origin); origin == "" {
			return api.WorkerRoute{}, errNoRoute{http.StatusBadRequest, "origin is not a repo's origin"}
		}
	} else if name == "" {
		return api.WorkerRoute{}, errNoRoute{http.StatusBadRequest, "name the repo by origin or repo"}
	}
	hs, origin, err := s.readHolders(ctx, tenant, origin, name)
	if err != nil {
		return api.WorkerRoute{}, err
	}
	if len(hs) == 0 {
		what := name
		if what == "" {
			what = origin
		}
		return api.WorkerRoute{}, errNoRoute{http.StatusNotFound, "no online worker in this tenant has " + what}
	}
	cfg := s.cfgFor(ctx)
	for i := range hs {
		hs[i].primary = hs[i].worker == cfg.PrimaryWorker(hs[i].repo.Name)
	}
	// Newest fetch first, a copy never fetched last, then by name.
	slices.SortStableFunc(hs, func(a, b readHolder) int {
		return cmp.Or(cmp.Compare(b.repo.Fetched, a.repo.Fetched), cmp.Compare(a.worker, b.worker))
	})

	pick, why := -1, ""
	switch {
	case lane != "":
		r, err := s.routeWorker(ctx, origin, "", pinned, lane)
		if err != nil {
			return api.WorkerRoute{}, err
		}
		pick = slices.IndexFunc(hs, func(h readHolder) bool { return h.worker == r.Worker })
		why = "the lane's own worker"
	case pinned != "":
		pick = slices.IndexFunc(hs, func(h readHolder) bool { return h.worker == pinned })
		if pick < 0 {
			return api.WorkerRoute{}, errNoRoute{http.StatusConflict, fmt.Sprintf("worker %s is not online with %s", pinned, cmp.Or(name, origin))}
		}
		why = "the worker you chose"
	default:
		if i := slices.IndexFunc(hs, func(h readHolder) bool { return h.primary }); i >= 0 {
			pick, why = i, "the repo's primary worker"
		} else {
			pick, why = 0, "the most recently fetched copy"
			if p := cfg.PrimaryWorker(hs[0].repo.Name); p != "" {
				why = fmt.Sprintf("the most recently fetched copy: the primary worker %s is not online with it", p)
			}
		}
	}
	if pick < 0 {
		return api.WorkerRoute{}, errNoRoute{http.StatusConflict, "the lane's worker is not online with the repo"}
	}
	chosen := hs[pick]
	out := api.WorkerRoute{Worker: chosen.worker, Why: why, Repo: chosen.repo.Name, Fetched: chosen.repo.Fetched}
	for i, h := range append([]readHolder{chosen}, slices.Delete(slices.Clone(hs), pick, pick+1)...) {
		out.Candidates = append(out.Candidates, api.ReadCandidate{Worker: h.worker, Repo: h.repo.Name, Fetched: h.repo.Fetched, Primary: h.primary})
		if i > 0 {
			out.Others = append(out.Others, h.worker)
		}
	}
	return out, nil
}
