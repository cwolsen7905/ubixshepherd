package daemon

// The tenant's repo profiles travel with every action a controller sends a worker
// (docs/tenant-settings.md, "Runs on a worker"). The controller sends what the tenant's
// settings say for the repos the worker reports; the worker runs on them capped by its own
// config (tenantconf.Cap), so a controller can lower what agents may do on a worker and
// never raise it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/tenantconf"
)

// ctrlProfilesKey is the setting a worker keeps its controller's last profiles under, so a
// restart runs on them until the next action brings new ones.
const ctrlProfilesKey = "cluster.controller_profiles"

// errProfilesTooBig is a tenant whose profiles for a worker's repos do not fit an action.
var errProfilesTooBig = fmt.Errorf("the tenant's repo profiles for this worker's repos come to more than %d KiB, more than an action carries", api.MaxLinkProfiles>>10)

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
func profileOfLink(l api.LinkProfile) config.Profile {
	plan := l.PlanFirst
	return config.Profile{
		Autonomy: config.Autonomy{Push: l.Push, Merge: l.Merge, Tag: l.Tag, Deploy: l.Deploy, PlanFirst: &plan, MergeBots: l.MergeBots},
		Agent:    config.AgentOpts{PermissionMode: l.PermissionMode, Model: l.Model, Effort: l.Effort},
		Agents:   l.Agents, MaxRuns: l.MaxRuns, Forbid: l.Forbid,
	}
}

// linkProfiles are the tenant's profiles for the repos the worker reports, to send with an
// action; nil when the tenant keeps no settings, so the worker runs on its own config as it
// did before. Settings that do not load over the file refuse the action: a worker must not
// run on less than the person set.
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
		return nil, fmt.Errorf("the tenant's settings do not load, so its repo profiles cannot be sent to %s: %w", worker, err)
	}
	slug := pr.tenantSlug
	if slug == "" {
		slug = "default"
	}
	out := &api.LinkProfiles{Tenant: slug, Version: cur.Version, Defaults: linkProfileOf(cfg.Defaults), Repos: map[string]api.LinkProfile{}}
	s.cluster.mu.Lock()
	var names []string
	if l := s.cluster.links[worker]; l != nil {
		for _, r := range l.repos {
			names = append(names, r.Name)
		}
	}
	s.cluster.mu.Unlock()
	for _, n := range names {
		if _, ok := cfg.Repos[n]; ok {
			out.Repos[n] = linkProfileOf(cfg.Profile(n))
		}
	}
	if b, _ := json.Marshal(out); len(b) > api.MaxLinkProfiles {
		return nil, errProfilesTooBig
	}
	return out, nil
}

// actProfiles answers the action with an error when the profiles cannot be sent; ok is
// false then.
func (s *Server) actProfiles(w http.ResponseWriter, ctx context.Context, worker string) (*api.LinkProfiles, bool) {
	p, err := s.linkProfiles(ctx, worker)
	switch {
	case errors.Is(err, errProfilesTooBig):
		writeError(w, http.StatusRequestEntityTooLarge, err)
		return nil, false
	case err != nil:
		writeError(w, http.StatusConflict, err)
		return nil, false
	}
	return p, true
}

// localConfig is the config this daemon has of its own: its file with the default
// tenant's settings over it, before any controller's profiles.
func (s *Server) localConfig() config.Config {
	if p := s.local.Load(); p != nil {
		return *p
	}
	return s.Config
}

// capByController is cfg capped by the controller's profiles this worker holds, or cfg
// when it holds none.
func (s *Server) capByController(cfg config.Config) config.Config {
	p := s.ctrlProfiles.Load()
	if p == nil {
		return cfg
	}
	repos := map[string]config.Profile{}
	for n, l := range p.Repos {
		repos[n] = profileOfLink(l)
	}
	return tenantconf.CapConfig(cfg, profileOfLink(p.Defaults), repos)
}

// takeProfiles is a worker taking the profiles an action carried: when they differ from
// those it holds, it keeps them (in memory and in its store, for a restart) and runs on
// its own config capped by them from now. An action with none clears them: the tenant
// keeps no settings at the controller, so the worker's own config is the whole story.
func (s *Server) takeProfiles(ctx context.Context, p *api.LinkProfiles) {
	var next []byte
	if p != nil {
		next, _ = json.Marshal(p)
	}
	var cur []byte
	if old := s.ctrlProfiles.Load(); old != nil {
		cur, _ = json.Marshal(old)
	}
	if bytes.Equal(cur, next) {
		return
	}
	s.reloadMu.Lock()
	s.ctrlProfiles.Store(p)
	s.applyConfig(s.localConfig())
	s.reloadMu.Unlock()
	if s.Store != nil {
		if err := s.Store.ForTenant(store.DefaultTenantID).SetSetting(ctx, ctrlProfilesKey, string(next)); err != nil {
			s.Log.Warn("keep the controller's profiles", "err", err)
		}
	}
	if p == nil {
		s.Log.Info("the controller sends no repo profiles now: running on this worker's own config")
		s.postFeed(ctx, FeedConfig, 0, "the controller's repo profiles are no longer in force: this worker runs on its own config")
		return
	}
	names := slices.Sorted(maps.Keys(p.Repos))
	s.Log.Info("running on the controller's repo profiles, capped by this worker's config", "tenant", p.Tenant, "version", p.Version, "repos", names)
	what := "its defaults"
	if len(names) > 0 {
		what += " and " + strings.Join(names, ", ")
	}
	s.postFeed(ctx, FeedConfig, 0, fmt.Sprintf("the controller's repo profiles (tenant %s, version %d: %s) are in force, capped by this worker's config", p.Tenant, p.Version, what))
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
	var p api.LinkProfiles
	if err := json.Unmarshal([]byte(v), &p); err != nil {
		s.Log.Warn("the controller's kept profiles do not read; running on this worker's own config", "err", err)
		return
	}
	s.reloadMu.Lock()
	s.ctrlProfiles.Store(&p)
	s.applyConfig(s.localConfig())
	s.reloadMu.Unlock()
}
