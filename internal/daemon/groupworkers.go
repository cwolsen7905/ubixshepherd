package daemon

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/workspace"
)

// A controller holds no checkouts, so its groups' repos are on its workers. They are
// matched to a group by normalised origin (workspace.NormalizeRemote): the SSH and
// HTTPS forms of one remote, with or without .git, in any case of host, are one repo.

// heldRepos are the repos the tenant's online workers hold, from their last repos frame,
// by worker and then name, and which of the tenant's workers are online. Nil on a daemon
// that is not a controller.
func (s *Server) heldRepos(ctx context.Context, tenant int64) ([]api.GroupWorkerRepo, map[string]bool) {
	if !s.LiveConfig().Cluster.IsController() {
		return nil, nil
	}
	type link struct {
		name  string
		repos []api.LinkRepo
	}
	var links []link
	s.cluster.mu.Lock()
	for name, l := range s.cluster.links {
		links = append(links, link{name, slices.Clone(l.repos)})
	}
	s.cluster.mu.Unlock()
	online := map[string]bool{}
	var out []api.GroupWorkerRepo
	for _, l := range links {
		// The same scoping as the workers' waiting items: only the caller's tenant's.
		if s.workerTenant(ctx, l.name) != tenantOrDefault(tenant) {
			continue
		}
		online[l.name] = true
		for _, r := range l.repos {
			if o := workspace.NormalizeRemote(r.Origin); o != "" {
				out = append(out, api.GroupWorkerRepo{Worker: l.name, Name: r.Name, Origin: o})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Worker != out[j].Worker {
			return out[i].Worker < out[j].Worker
		}
		return out[i].Name < out[j].Name
	})
	return out, online
}

// looksLikeOrigin says a group member is written as a remote rather than a repo name:
// a URL, an scp-like user@host:path, or host/path whose host has a dot.
func looksLikeOrigin(m string) bool {
	if strings.Contains(m, "://") {
		return true
	}
	if at := strings.Index(m, "@"); at >= 0 && strings.Contains(m[at:], ":") {
		return true
	}
	host, rest, ok := strings.Cut(m, "/")
	return ok && rest != "" && strings.Contains(host, ".")
}

// memberOrigins are the normalised origins a group member names. A repo of the
// controller's own by that name with a remote is that remote alone. Otherwise the member
// may be written as a remote (gitlab.example.com/group/app, or its SSH or HTTPS URL), and
// it matches every worker repo the worker calls by that name.
func memberOrigins(member string, local map[string]string, held []api.GroupWorkerRepo) []string {
	if o := local[member]; o != "" {
		return []string{o}
	}
	var out []string
	if looksLikeOrigin(member) {
		if o := workspace.NormalizeRemote(member); o != "" {
			out = append(out, o)
		}
	}
	for _, r := range held {
		if r.Name == member && !slices.Contains(out, r.Origin) {
			out = append(out, r.Origin)
		}
	}
	return out
}

// groupOrigins maps each normalised origin a group names to that group. Groups
// are taken by name, and an origin two of them name stays with the first, as a repo is in
// at most one group. local is the controller's own repos' origins by name.
func groupOrigins(cfg config.Config, local map[string]string, held []api.GroupWorkerRepo) map[string]string {
	names := make([]string, 0, len(cfg.Groups))
	for n := range cfg.Groups {
		names = append(names, n)
	}
	sort.Strings(names)
	out := map[string]string{}
	for _, n := range names {
		for _, m := range cfg.Groups[n].Repos {
			for _, o := range memberOrigins(m, local, held) {
				if _, taken := out[o]; !taken {
					out[o] = n
				}
			}
		}
	}
	return out
}

// workerMembers are the worker repos and lanes in a group, by origin; name "" is
// Unassigned: those whose origin no group names. A lane with no origin yet (opened
// through the controller, before its worker's next waiting frame) is in none.
func (d *groupData) workerMembers(name string) ([]api.GroupWorkerRepo, []api.GroupWorkerLane) {
	var repos []api.GroupWorkerRepo
	for _, r := range d.workerRepos {
		if d.originGroup[r.Origin] == name {
			repos = append(repos, r)
		}
	}
	var lanes []api.GroupWorkerLane
	for _, l := range d.workerLanes {
		if l.Origin != "" && d.originGroup[l.Origin] == name {
			lanes = append(lanes, l)
		}
	}
	return repos, lanes
}
