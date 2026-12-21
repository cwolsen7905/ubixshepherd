package daemon

// A tenant's own settings, kept in the store (api/tenantsettings.go,
// docs/tenant-settings.md). Each request reads and writes its own tenant's: the store's
// view is the tenant's, and only the default tenant's settings lie over the config file.
// The default tenant's are also what the daemon runs on: a save puts them in force at
// once, as a reload of the file does.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/configedit"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/tenantconf"
)

// canWriteTenantSettings says whether the caller may change its tenant's settings, and
// when not, why. The route rules already hold a browser or device to an admin; this is
// what the read says.
func canWriteTenantSettings(p principal) (bool, string) {
	switch p.Role {
	case RoleOperator:
		return true, ""
	case RoleWeb:
		if p.role == "" || atLeast(p.role, auth.RoleAdmin) {
			return true, ""
		}
		return false, "only an admin of the tenant may change its settings"
	}
	return false, "only a person may change a tenant's settings"
}

// tenantSettingsStore is the request's tenant's settings, or nil when the store keeps
// none (answered with 501).
func (s *Server) tenantSettingsStore(w http.ResponseWriter, ctx context.Context) store.SettingsStore {
	ss, ok := s.db(ctx).(store.SettingsStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, errors.New("this store keeps no tenant settings"))
		return nil
	}
	return ss
}

// settingsBase is the file a tenant's settings lie over: the config file's bytes for the
// default tenant (nil when it has none yet), nothing for any other.
func (s *Server) settingsBase(tenant int64) ([]byte, error) {
	if tenantOrDefault(tenant) != store.DefaultTenantID || s.ConfigPath == "" {
		return nil, nil
	}
	b, err := os.ReadFile(s.ConfigPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

func settingsETag(version int64) string { return "v" + strconv.FormatInt(version, 10) }

// tenantSettingsDoc is GET /v1/tenant-settings.
func (s *Server) tenantSettingsDoc(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ss := s.tenantSettingsStore(w, ctx)
	if ss == nil {
		return
	}
	p := principalOf(ctx)
	cur, err := ss.TenantSettings(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	base, err := s.settingsBase(p.tenant)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.TenantSettingsDoc{Tenant: p.tenantSlug, ETag: settingsETag(cur.Version), Version: cur.Version, UpdatedBy: cur.UpdatedBy}
	if out.Tenant == "" {
		out.Tenant = "default"
	}
	if cur.Version > 0 {
		u := cur.Updated
		out.Updated = &u
	}
	if base != nil {
		out.File = s.ConfigPath
	}
	out.CanWrite, out.Why = canWriteTenantSettings(p)
	out.Raw = map[string]any{}
	if err := yaml.Unmarshal([]byte(cur.Doc), &out.Raw); err != nil || out.Raw == nil {
		out.Raw = map[string]any{}
	}
	over := []byte(cur.Doc)
	cfg, err := tenantconf.Compose(base, over)
	if err != nil {
		out.Invalid = configedit.Problems(err)
		over = nil
		if cfg, err = tenantconf.Compose(base, nil); err != nil {
			cfg = config.Default()
		}
	}
	if out.Origins, err = tenantconf.Origins(base, over); err != nil {
		out.Origins = map[string]string{}
	}
	eff := toMap(cfg)
	out.Effective = map[string]any{}
	for _, k := range tenantconf.Sections {
		if v, ok := eff[k]; ok {
			out.Effective[k] = v
		}
	}
	for sec, keys := range tenantconf.Partial {
		if d, ok := out.Effective[sec].(map[string]any); ok {
			keep := map[string]any{}
			for _, k := range keys {
				if v, ok := d[k]; ok {
					keep[k] = v
				}
			}
			out.Effective[sec] = keep
		}
	}
	// A profile's raw is the tenant's own document, so an editor shows what the file or the
	// defaults give as inherited, and unsetting a key gives that value back.
	set := func(prefix string) []string {
		paths := []string{}
		for _, path := range slices.Sorted(maps.Keys(out.Origins)) {
			if out.Origins[path] == tenantconf.FromTenant && strings.HasPrefix(path, prefix) {
				paths = append(paths, strings.TrimPrefix(path, prefix))
			}
		}
		return paths
	}
	out.Defaults = api.ConfigProfile{Raw: subMap(out.Raw, "defaults"), Effective: toMap(cfg.Defaults), Overridden: set("defaults.")}
	out.Repos = map[string]api.ConfigProfile{}
	for name := range cfg.Repos {
		out.Repos[name] = api.ConfigProfile{Raw: subMap(subMap(out.Raw, "repos"), name), Effective: toMap(cfg.Profile(name)), Overridden: set("repos." + name + ".")}
	}
	out.Groups = map[string]any{}
	for name := range cfg.Groups {
		out.Groups[name] = map[string]any{"raw": subMap(groupsRaw(out.Raw), name), "effective": toMap(cfg.Group(name))}
	}
	out.LegacyProjects = out.Groups
	for _, sec := range configSections() {
		if len(sec.Root) > 0 && slices.Contains(tenantconf.Sections, sec.Root[0]) {
			if keys := tenantconf.Partial[sec.Root[0]]; keys != nil {
				sec.Fields = slices.DeleteFunc(slices.Clone(sec.Fields), func(f api.ConfigField) bool {
					return len(f.Key) == 0 || !slices.Contains(keys, f.Key[0])
				})
			}
			out.Sections = append(out.Sections, sec)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// settingsPlan is a change to a tenant's settings as it would be saved.
type settingsPlan struct {
	ss         store.SettingsStore
	cur        store.TenantSettings
	next       []byte
	diff       string
	risk       []api.ConfigRisk
	changed    bool
	nextConfig config.Config
}

// planSettings applies ops to the tenant's settings as they are now and says what it
// would write. ok is false when it has already answered. etag "" skips the check (a dry
// run of an import).
func (s *Server) planSettings(w http.ResponseWriter, ctx context.Context, etag string, ops []configedit.Op) (settingsPlan, bool) {
	var p settingsPlan
	if p.ss = s.tenantSettingsStore(w, ctx); p.ss == nil {
		return p, false
	}
	var err error
	if p.cur, err = p.ss.TenantSettings(ctx); err != nil {
		s.fail(w, err)
		return p, false
	}
	if etag != "" && etag != settingsETag(p.cur.Version) {
		writeJSON(w, http.StatusConflict, api.ConfigRefusal{Error: "the tenant's settings changed since they were read; read them again and apply the change again"})
		return p, false
	}
	base, err := s.settingsBase(principalOf(ctx).tenant)
	if err != nil {
		s.fail(w, err)
		return p, false
	}
	next, cfg, err := tenantconf.Edit(base, []byte(p.cur.Doc), ops)
	if err != nil {
		var ve *configedit.ValidationError
		if errors.As(err, &ve) {
			writeJSON(w, http.StatusUnprocessableEntity, api.ConfigRefusal{Error: "the change makes settings that do not load: " + ve.Problems[0], Problems: ve.Problems})
		} else {
			writeError(w, http.StatusBadRequest, err)
		}
		return p, false
	}
	p.next, p.nextConfig = next, cfg
	p.changed = string(next) != p.cur.Doc
	p.diff = configedit.Diff(p.cur.Doc, string(next))
	// What is in force now: the settings over the file, or the file alone when they no
	// longer load over it.
	prev, err := tenantconf.Compose(base, []byte(p.cur.Doc))
	if err != nil {
		if prev, err = tenantconf.Compose(base, nil); err != nil {
			prev = config.Default()
		}
	}
	for _, rk := range configedit.Risks(prev, cfg) {
		p.risk = append(p.risk, api.ConfigRisk(rk))
	}
	return p, true
}

func opsOf(in []api.ConfigOp) []configedit.Op {
	out := make([]configedit.Op, len(in))
	for i, o := range in {
		out[i] = configedit.Op{Path: o.Path, Value: o.Value, Unset: o.Unset}
	}
	return out
}

// unconfirmed are the risks not in confirm.
func unconfirmed(risk []api.ConfigRisk, confirm []string) []api.ConfigRisk {
	var out []api.ConfigRisk
	for _, rk := range risk {
		if !slices.Contains(confirm, rk.Path) {
			out = append(out, rk)
		}
	}
	return out
}

// tenantSettingsPreview is POST /v1/tenant-settings/preview.
func (s *Server) tenantSettingsPreview(w http.ResponseWriter, r *http.Request) {
	var ch api.ConfigChange
	if !decode(w, r, &ch) {
		return
	}
	if len(ch.Ops) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("no changes"))
		return
	}
	p, ok := s.planSettings(w, r.Context(), ch.ETag, opsOf(ch.Ops))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, api.ConfigPreview{ETag: settingsETag(p.cur.Version), Diff: p.diff, Risky: p.risk})
}

// tenantSettingsSave is PUT /v1/tenant-settings.
func (s *Server) tenantSettingsSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if ok, why := canWriteTenantSettings(principalOf(ctx)); !ok {
		writeError(w, http.StatusForbidden, errors.New(why))
		return
	}
	var ch api.ConfigChange
	if !decode(w, r, &ch) {
		return
	}
	if len(ch.Ops) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("no changes"))
		return
	}
	if ch.ETag == "" {
		writeError(w, http.StatusBadRequest, errors.New("a change names the etag of the settings it was made against"))
		return
	}
	p, ok := s.planSettings(w, ctx, ch.ETag, opsOf(ch.Ops))
	if !ok {
		return
	}
	if un := unconfirmed(p.risk, ch.Confirm); len(un) > 0 {
		writeJSON(w, http.StatusPreconditionRequired, api.ConfigRefusal{
			Error: fmt.Sprintf("this change gives agents more power (%s) and needs confirming", un[0].Path), Risky: un})
		return
	}
	saved, ok := s.writeSettings(w, ctx, p)
	if !ok {
		return
	}
	out := api.TenantSettingsSaved{ETag: settingsETag(saved.Version), Version: saved.Version, Diff: p.diff}
	out.Applied, out.ApplyError = s.applyIfDefault(ctx)
	writeJSON(w, http.StatusOK, out)
}

// writeSettings saves a plan; a save someone else made first is a 409.
func (s *Server) writeSettings(w http.ResponseWriter, ctx context.Context, p settingsPlan) (store.TenantSettings, bool) {
	pr := principalOf(ctx)
	by := s.userName(ctx, pr.actingUser())
	if by == "" {
		by = "operator"
	}
	saved, err := p.ss.PutTenantSettings(ctx, string(p.next), p.cur.Version, by)
	if errors.Is(err, store.ErrConflict) {
		writeJSON(w, http.StatusConflict, api.ConfigRefusal{Error: "the tenant's settings changed since they were read; read them again and apply the change again"})
		return saved, false
	}
	if err != nil {
		s.fail(w, err)
		return saved, false
	}
	s.Log.Info("tenant settings saved", "tenant", pr.tenantSlug, "by", by, "version", saved.Version)
	return saved, true
}

// applyIfDefault puts the default tenant's settings in force on this daemon after a
// save of them; another tenant's change nothing here.
func (s *Server) applyIfDefault(ctx context.Context) (bool, string) {
	if tenantOrDefault(principalOf(ctx).tenant) != store.DefaultTenantID {
		return false, ""
	}
	if err := s.ReloadConfig(ctx); err != nil {
		return false, err.Error()
	}
	return true, ""
}

// tenantSettingsImport is POST /v1/tenant-settings/import.
func (s *Server) tenantSettingsImport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in api.SettingsImport
	if !decode(w, r, &in) {
		return
	}
	if !in.DryRun {
		if ok, why := canWriteTenantSettings(principalOf(ctx)); !ok {
			writeError(w, http.StatusForbidden, errors.New(why))
			return
		}
		if in.ETag == "" {
			writeError(w, http.StatusBadRequest, errors.New("an import names the etag of the settings it was shown against: run it with dry_run first"))
			return
		}
	}
	ops, skipped, err := tenantconf.Import([]byte(in.YAML))
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, api.ConfigRefusal{Error: err.Error(), Problems: configedit.Problems(err)})
		return
	}
	out := api.SettingsImported{Skipped: skipped, Entries: []string{}}
	for _, o := range ops {
		out.Entries = append(out.Entries, strings.Join(o.Path, "."))
	}
	etag := in.ETag
	if in.DryRun {
		etag = ""
	}
	var p settingsPlan
	if len(ops) > 0 {
		var ok bool
		if p, ok = s.planSettings(w, ctx, etag, ops); !ok {
			return
		}
	} else {
		ss := s.tenantSettingsStore(w, ctx)
		if ss == nil {
			return
		}
		if p.cur, err = ss.TenantSettings(ctx); err != nil {
			s.fail(w, err)
			return
		}
		p.next = []byte(p.cur.Doc)
	}
	out.ETag, out.Diff, out.Risky, out.Changed = settingsETag(p.cur.Version), p.diff, p.risk, p.changed
	if in.DryRun || !p.changed {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if un := unconfirmed(p.risk, in.Confirm); len(un) > 0 {
		writeJSON(w, http.StatusPreconditionRequired, api.ConfigRefusal{
			Error: fmt.Sprintf("this import gives agents more power (%s) and needs confirming", un[0].Path), Risky: un})
		return
	}
	saved, ok := s.writeSettings(w, ctx, p)
	if !ok {
		return
	}
	out.ETag, out.Written = settingsETag(saved.Version), true
	out.Applied, out.ApplyError = s.applyIfDefault(ctx)
	writeJSON(w, http.StatusOK, out)
}

// cfgFor is the config as the request's tenant sees it: the config in force for the
// default tenant (and background work), and for any other tenant the daemon's own settings
// with that tenant's sections from its settings over the defaults. A read that lists repo
// profiles or groups uses it, so one tenant never sees another's.
func (s *Server) cfgFor(ctx context.Context) config.Config {
	live := s.LiveConfig()
	t := tenantOrDefault(principalOf(ctx).tenant)
	if t == store.DefaultTenantID {
		return live
	}
	doc := ""
	if ss, ok := s.db(ctx).(store.SettingsStore); ok {
		if cur, err := ss.TenantSettings(ctx); err == nil {
			doc = cur.Doc
		}
	}
	tc, err := tenantconf.Compose(nil, []byte(doc))
	if err != nil {
		tc = config.Default()
	}
	return tenantconf.Graft(live, tc)
}

// withTenantSettings is the config the daemon runs on: the file's (next, read from raw)
// with the default tenant's settings over it. With none it is next as it is, and has is
// false.
func (s *Server) withTenantSettings(ctx context.Context, next config.Config, raw []byte) (cfg config.Config, has bool, err error) {
	if s.Store == nil {
		return next, false, nil
	}
	ss, ok := s.Store.ForTenant(store.DefaultTenantID).(store.SettingsStore)
	if !ok {
		return next, false, nil
	}
	cur, err := ss.TenantSettings(ctx)
	if err != nil {
		return next, false, fmt.Errorf("read the default tenant's settings: %w", err)
	}
	if strings.TrimSpace(cur.Doc) == "" {
		return next, false, nil
	}
	cfg, err = tenantconf.Compose(raw, []byte(cur.Doc))
	if err != nil {
		return next, true, fmt.Errorf("the default tenant's settings do not load over the config file: %w", err)
	}
	return cfg, true, nil
}

// startTenantSettings puts the default tenant's settings in force when the daemon
// starts. Settings that no longer load over the file (it was edited while the daemon was
// down) leave the daemon on the file alone, and the feed says so.
func (s *Server) startTenantSettings(ctx context.Context) {
	raw, err := s.settingsBase(store.DefaultTenantID)
	if err != nil {
		return
	}
	cfg, has, err := s.withTenantSettings(ctx, s.LiveConfig(), raw)
	switch {
	case err != nil:
		s.Log.Error("tenant settings not applied", "err", err)
		s.postFeed(ctx, FeedConfig, 0, fmt.Sprintf("the default tenant's settings were not applied, running on the config file alone: %v", err))
	case has:
		s.applyConfig(cfg)
	}
}

// SettingsMigratedBy is who a migration of stored settings is saved as.
const SettingsMigratedBy = "shepherd"

// migrateTenantSettings renames the keys each tenant's stored settings still have under
// an old name (projects, now groups), as a save of its own, so a person reads and edits
// them under the new name. Settings that cannot be migrated are left as they are: they
// still load, read under the new name.
func (s *Server) migrateTenantSettings(ctx context.Context) {
	if s.Store == nil {
		return
	}
	tenants, err := s.Store.Tenants(ctx)
	if err != nil {
		s.Log.Error("tenant settings not migrated", "err", err)
		return
	}
	for _, t := range tenants {
		ss, ok := s.Store.ForTenant(t.ID).(store.SettingsStore)
		if !ok {
			return
		}
		cur, err := ss.TenantSettings(ctx)
		if err != nil || cur.Version == 0 {
			continue
		}
		next, changed, err := tenantconf.Migrate([]byte(cur.Doc))
		if err != nil {
			s.Log.Error("tenant settings not migrated", "tenant", t.Slug, "err", err)
			continue
		}
		if !changed {
			continue
		}
		saved, err := ss.PutTenantSettings(ctx, string(next), cur.Version, SettingsMigratedBy)
		if err != nil {
			s.Log.Error("tenant settings not migrated", "tenant", t.Slug, "err", err)
			continue
		}
		s.Log.Info("tenant settings migrated: projects renamed to groups", "tenant", t.Slug, "version", saved.Version)
	}
}
