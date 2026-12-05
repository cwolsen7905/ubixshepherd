package daemon

// The tenant's repo profiles travel with every action a controller sends a worker
// (docs/tenant-settings.md, "Runs on a worker"). The controller sends what the tenant's
// settings say for the repos the worker reports; the worker runs on them capped by its own
// config (tenantconf.Cap), so a controller can lower what agents may do on a worker and
// never raise it. A worker keeps the profiles by tenant, so one tenant's never replace or
// clear another's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/tenantconf"
	"github.com/ubixsys/ubixshepherd/internal/workspace"
)

// ctrlProfilesKey is the setting a worker keeps its controller's last profiles under, by
// tenant, so a restart runs on them until the next action brings new ones.
const ctrlProfilesKey = "cluster.controller_profiles"

var (
	// errProfilesTooBig is a tenant whose profiles for a worker's repos do not fit an action.
	errProfilesTooBig = fmt.Errorf("the tenant's repo profiles for this worker's repos come to more than %d KiB, more than an action carries", api.MaxLinkProfiles>>10)
	// errSettingsDoNotLoad is a tenant whose settings do not load, so there is no profile
	// to send.
	errSettingsDoNotLoad = errors.New("the tenant's settings do not load")
)

// linkProfileOf is the part of a profile a controller sends (tenantconf.Controlled).
func linkProfileOf(p config.Profile) api.LinkProfile {
	return api.LinkProfile{
		Push: p.Autonomy.Push, Merge: p.Autonomy.Merge, Tag: p.Autonomy.Tag, Deploy: p.Autonomy.Deploy,
		PlanFirst: p.Autonomy.PlanFirst == nil || *p.Autonomy.PlanFirst, MergeBots: p.Autonomy.MergeBots,
		PermissionMode: p.Agent.PermissionMode, Model: p.Agent.Model, Effort: p.Agent.Effort,
		Agents: p.Agents, MaxRuns: p.MaxRuns, Forbid: p.Forbid,
	}
}

// profileOfLink is a profile with only the controlled fields set, for tenantconf.Cap.
// Without models it leaves agent.model and agent.effort to the worker.
func profileOfLink(l api.LinkProfile, models bool) config.Profile {
	plan := l.PlanFirst
	p := config.Profile{
		Autonomy: config.Autonomy{Push: l.Push, Merge: l.Merge, Tag: l.Tag, Deploy: l.Deploy, PlanFirst: &plan, MergeBots: l.MergeBots},
		Agent:    config.AgentOpts{PermissionMode: l.PermissionMode},
		Agents:   l.Agents, MaxRuns: l.MaxRuns, Forbid: l.Forbid,
	}
	if models {
		p.Agent.Model, p.Agent.Effort = l.Model, l.Effort
	}
	return p
}

// linkProfiles are the tenant's profiles for the repos the worker reports, to send with an
// action; nil when the tenant keeps no settings, so the worker runs on its own config as it
// did before. A tenant's profile names a repo as its project members do: a worker's repo
// matches by normalised origin (through a controller repo of that name with a remote, or a
// name written as a remote) or, failing that, by the name the worker gives it. Settings
// that do not load are errSettingsDoNotLoad: a worker must not run on less than the
// person set.
func (s *Server) linkProfiles(ctx context.Context, worker string) (*api.LinkProfiles, error) {
	pr := principalOf(ctx)
	ss, ok := s.db(ctx).(store.SettingsStore)
	if !ok {
		return nil, nil
	}
	cur, err := ss.TenantSettings(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cur.Doc) == "" {
		return nil, nil
	}
	base, err := s.settingsBase(pr.tenant)
	if err != nil {
		return nil, err
	}
	cfg, err := tenantconf.Compose(base, []byte(cur.Doc))
	if err != nil {
		return nil, fmt.Errorf("%w, so its repo profiles cannot be sent to %s: %v", errSettingsDoNotLoad, worker, err)
	}
	slug := pr.tenantSlug
	if slug == "" {
		slug = "default"
	}
	out := &api.LinkProfiles{Tenant: slug, Version: cur.Version, Defaults: linkProfileOf(cfg.Defaults), Repos: map[string]api.LinkProfile{}}
	s.cluster.mu.Lock()
	var held []api.ProjectWorkerRepo
	if l := s.cluster.links[worker]; l != nil {
		for _, r := range l.repos {
			held = append(held, api.ProjectWorkerRepo{Worker: worker, Name: r.Name, Origin: workspace.NormalizeRemote(r.Origin)})
		}
	}
	s.cluster.mu.Unlock()
	local := map[string]string{} // the controller's own repos' origins, by name
	wss, err := s.db(ctx).Workspaces(ctx)
	if err != nil {
		return nil, err
	}
	for _, ws := range wss {
		repos, err := s.db(ctx).Repos(ctx, ws.ID)
		if err != nil {
			return nil, err
		}
		for _, rp := range repos {
			local[rp.Name] = workspace.NormalizeRemote(rp.Remote)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(cfg.Repos)) {
		for _, o := range memberOrigins(n, local, held) {
			for _, r := range held {
				if _, taken := out.Repos[r.Name]; !taken && o != "" && r.Origin == o {
					out.Repos[r.Name] = linkProfileOf(cfg.Profile(n))
				}
			}
		}
	}
	if b, _ := json.Marshal(out); len(b) > api.MaxLinkProfiles {
		return nil, errProfilesTooBig
	}
	return out, nil
}

// actProfiles answers the action with an error when the profiles cannot be sent; ok is
// false then. Settings that do not load are the person's to fix (409); too many profiles
// do not fit the link (413); anything else is the daemon's own failure (500).
func (s *Server) actProfiles(w http.ResponseWriter, ctx context.Context, worker string) (*api.LinkProfiles, bool) {
	p, err := s.linkProfiles(ctx, worker)
	switch {
	case err == nil:
		return p, true
	case errors.Is(err, errProfilesTooBig):
		writeError(w, http.StatusRequestEntityTooLarge, err)
	case errors.Is(err, errSettingsDoNotLoad):
		writeError(w, http.StatusConflict, err)
	default:
		s.fail(w, err)
	}
	return nil, false
}

// localConfig is the config this daemon has of its own: its file with the default
// tenant's settings over it, before any controller's profiles.
func (s *Server) localConfig() config.Config {
	if p := s.local.Load(); p != nil {
		return *p
	}
	return s.Config
}

// heldProfiles is a copy of the controller's profiles this worker holds, by tenant.
func (s *Server) heldProfiles() map[string]api.LinkProfiles {
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	return maps.Clone(s.ctrlHeld)
}

// capByController is cfg capped by every tenant's profiles this worker holds, in turn,
// so it never runs on more than any of them allows; cfg when it holds none. The model and
// effort a controller names apply only while one tenant's profiles are held: where several
// tenants are, the worker's own choice stands rather than whichever was capped last.
func (s *Server) capByController(cfg config.Config) config.Config {
	held := s.heldProfiles()
	tenants := slices.Sorted(maps.Keys(held))
	for _, t := range tenants {
		p := held[t]
		repos := map[string]config.Profile{}
		for n, l := range p.Repos {
			repos[n] = profileOfLink(l, len(tenants) == 1)
		}
		cfg = tenantconf.CapConfig(cfg, profileOfLink(p.Defaults, len(tenants) == 1), repos)
	}
	return cfg
}

// linkTenant is the tenant this worker's link is in, "default" for one that names none.
func (s *Server) linkTenant() string {
	if f, ok := s.loadLink(); ok && f.Tenant != "" {
		return f.Tenant
	}
	return "default"
}

// takeProfiles is a worker taking the profiles an action carried, for the tenant of its
// link: when they differ from those it holds for that tenant, it keeps them (in memory and
// in its store, for a restart) and runs on its own config capped by them from now. An
// action with none clears that tenant's: it keeps no settings at the controller. Another
// tenant's held profiles are never touched. Profiles that name a tenant other than the
// link's are refused: a credential does not move between tenants.
func (s *Server) takeProfiles(ctx context.Context, p *api.LinkProfiles) error {
	tenant := s.linkTenant()
	if p != nil && p.Tenant != "" && p.Tenant != tenant {
		return fmt.Errorf("the action carries tenant %s's repo profiles, and this worker is linked in tenant %s", p.Tenant, tenant)
	}
	s.reloadMu.Lock()
	s.ctrlMu.Lock()
	old, had := s.ctrlHeld[tenant]
	if (p == nil && !had) || (p != nil && had && reflect.DeepEqual(old, *p)) {
		s.ctrlMu.Unlock()
		s.reloadMu.Unlock()
		return nil
	}
	if s.ctrlHeld == nil {
		s.ctrlHeld = map[string]api.LinkProfiles{}
	}
	if p == nil {
		delete(s.ctrlHeld, tenant)
	} else {
		s.ctrlHeld[tenant] = *p
	}
	keep, _ := json.Marshal(s.ctrlHeld)
	s.ctrlMu.Unlock()
	s.applyConfig(s.localConfig())
	s.reloadMu.Unlock()
	if s.Store != nil {
		if err := s.Store.ForTenant(store.DefaultTenantID).SetSetting(ctx, ctrlProfilesKey, string(keep)); err != nil {
			s.Log.Warn("keep the controller's profiles", "err", err)
		}
	}
	if p == nil {
		s.Log.Info("the controller sends no repo profiles for this tenant now", "tenant", tenant)
		s.postFeed(ctx, FeedConfig, 0, fmt.Sprintf("the controller's repo profiles for tenant %s are no longer in force", tenant))
		return nil
	}
	names := slices.Sorted(maps.Keys(p.Repos))
	s.Log.Info("running on the controller's repo profiles, capped by this worker's config", "tenant", tenant, "version", p.Version, "repos", names)
	what := "its defaults"
	if len(names) > 0 {
		what += " and " + strings.Join(names, ", ")
	}
	s.postFeed(ctx, FeedConfig, 0, fmt.Sprintf("the controller's repo profiles (tenant %s, version %d: %s) are in force, capped by this worker's config", tenant, p.Version, what))
	return nil
}

// loadProfiles takes up, at start, the controller's profiles a worker kept.
func (s *Server) loadProfiles(ctx context.Context) {
	if s.Store == nil {
		return
	}
	v, err := s.Store.ForTenant(store.DefaultTenantID).Setting(ctx, ctrlProfilesKey)
	if err != nil || v == "" {
		return
	}
	var held map[string]api.LinkProfiles
	if err := json.Unmarshal([]byte(v), &held); err != nil {
		s.Log.Warn("the controller's kept profiles do not read; running on this worker's own config", "err", err)
		return
	}
	s.reloadMu.Lock()
	s.ctrlMu.Lock()
	s.ctrlHeld = held
	s.ctrlMu.Unlock()
	s.applyConfig(s.localConfig())
	s.reloadMu.Unlock()
}

// sortedTenants is for tests: the tenants whose profiles a worker holds.
func (s *Server) sortedTenants() []string {
	out := slices.Collect(maps.Keys(s.heldProfiles()))
	sort.Strings(out)
	return out
}
