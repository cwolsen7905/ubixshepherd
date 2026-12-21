package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/store/sqlite"
)

const settingsFile = `daemon:
  max_runs: 3
defaults:
  gate: make check
repos:
  api:
    base_branch: dev
    agent:
      model:
        claude: opus
`

// The laptop's file being imported: two repos, a group under its old key, projects,
// and the desk's model.
const laptopFile = `daemon:
  listen: 127.0.0.1:0
repos:
  api:
    agent:
      model:
        claude: sonnet
  web:
    gate: npm test
projects:
  core:
    repos: [api, web]
desk:
  model: haiku
`

// settingsDaemon is a daemon on a config file, with a second tenant "other".
func settingsDaemon(t *testing.T) (*Server, string) {
	t.Helper()
	s, ts := newServer(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(settingsFile), 0o600); err != nil {
		t.Fatal(err)
	}
	s.ConfigPath = path
	if err := s.ReloadConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	dir := s.Store.(*sqlite.DB).Users().(interface {
		AddTenant(ctx context.Context, slug, name, owner string, now time.Time) (store.Tenant, error)
	})
	if _, err := dir.AddTenant(context.Background(), "other", "Other", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	return s, ts.URL
}

// opCall calls the API with the operator token in a tenant ("" for the default).
func opCall(t *testing.T, s *Server, base, tenant, method, path string, body, out any) int {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, base+path, rd)
	req.Header.Set("Authorization", "Bearer "+s.Token)
	if tenant != "" {
		req.Header.Set(api.TenantHeader, tenant)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

// On a daemon with no settings in the store nothing changes: the file is in force, and
// every value read says it came from the file.
func TestTenantSettingsNoneIsTheFile(t *testing.T) {
	s, base := settingsDaemon(t)
	var doc api.TenantSettingsDoc
	if code := opCall(t, s, base, "", "GET", api.PathTenantSettings, nil, &doc); code != http.StatusOK {
		t.Fatalf("GET: %d", code)
	}
	if doc.Version != 0 || doc.ETag != "v0" || doc.File != s.ConfigPath || !doc.CanWrite {
		t.Errorf("doc = %+v", doc)
	}
	if doc.Origins["repos.api.base_branch"] != "file" || doc.Origins["defaults.gate"] != "file" {
		t.Errorf("origins = %v", doc.Origins)
	}
	if _, ok := doc.Origins["daemon.max_runs"]; ok {
		t.Error("the machine's daemon.max_runs is shown as a tenant setting")
	}
	if doc.Repos["api"].Effective["gate"] != "make check" {
		t.Errorf("api effective = %v", doc.Repos["api"].Effective)
	}
	// Another tenant has no file under it: none of the default tenant's repos.
	var other api.TenantSettingsDoc
	opCall(t, s, base, "other", "GET", api.PathTenantSettings, nil, &other)
	if other.Tenant != "other" || other.File != "" || len(other.Repos) != 0 || len(other.Origins) != 0 {
		t.Errorf("other tenant = %+v", other)
	}
}

// An import shows what it writes, writes only when asked, is idempotent, and on the
// default tenant puts the settings in force over the file, key by key.
func TestTenantSettingsImport(t *testing.T) {
	s, base := settingsDaemon(t)
	var dry api.SettingsImported
	if code := opCall(t, s, base, "", "POST", api.PathTenantSettingsImport, api.SettingsImport{YAML: laptopFile, DryRun: true}, &dry); code != http.StatusOK {
		t.Fatalf("dry run: %d", code)
	}
	if strings.Join(dry.Entries, " ") != "desk groups.core repos.api repos.web" || strings.Join(dry.Skipped, ",") != "daemon.listen" || !dry.Changed || dry.Written {
		t.Errorf("dry run = %+v", dry)
	}
	if !strings.Contains(dry.Diff, "+  web:") || dry.ETag != "v0" {
		t.Errorf("dry run diff %q etag %q", dry.Diff, dry.ETag)
	}
	if got := s.LiveConfig().Profile("api").Agent.Model["claude"]; got != "opus" {
		t.Fatalf("a dry run changed the config in force: %s", got)
	}
	// Writing needs the etag the person was shown.
	if code := opCall(t, s, base, "", "POST", api.PathTenantSettingsImport, api.SettingsImport{YAML: laptopFile}, nil); code != http.StatusBadRequest {
		t.Errorf("import with no etag: %d", code)
	}
	var done api.SettingsImported
	if code := opCall(t, s, base, "", "POST", api.PathTenantSettingsImport, api.SettingsImport{YAML: laptopFile, ETag: dry.ETag}, &done); code != http.StatusOK {
		t.Fatalf("import: %d", code)
	}
	if !done.Written || !done.Applied || done.ETag != "v1" {
		t.Errorf("import = %+v", done)
	}
	live := s.LiveConfig()
	api0 := live.Profile("api")
	if api0.Agent.Model["claude"] != "sonnet" || api0.BaseBranch != "dev" || live.Profile("web").Gate != "npm test" || live.Desk.Model != "haiku" || live.Daemon.MaxRuns != 3 {
		t.Errorf("in force after import: api %+v, web gate %q, desk %q, max_runs %d", api0, live.Profile("web").Gate, live.Desk.Model, live.Daemon.MaxRuns)
	}
	// A second import writes nothing.
	var again api.SettingsImported
	opCall(t, s, base, "", "POST", api.PathTenantSettingsImport, api.SettingsImport{YAML: laptopFile, ETag: "v1"}, &again)
	if again.Changed || again.Written || again.ETag != "v1" {
		t.Errorf("second import = %+v", again)
	}
	// Reads say where each value came from.
	var doc api.TenantSettingsDoc
	opCall(t, s, base, "", "GET", api.PathTenantSettings, nil, &doc)
	for path, want := range map[string]string{"repos.api.agent.model.claude": "tenant", "repos.api.base_branch": "file", "desk.model": "tenant", "defaults.gate": "file"} {
		if doc.Origins[path] != want {
			t.Errorf("origin of %s = %q, want %q", path, doc.Origins[path], want)
		}
	}
	if strings.Join(doc.Repos["api"].Overridden, ",") != "agent.model.claude" {
		t.Errorf("api overridden = %v", doc.Repos["api"].Overridden)
	}
	// A reload of the file keeps the settings over it, and so does a new start.
	if err := s.ReloadConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.LiveConfig().Desk.Model != "haiku" {
		t.Error("a reload dropped the tenant's settings")
	}
	s.applyConfig(config.Default())
	s.startTenantSettings(context.Background())
	if s.LiveConfig().Desk.Model != "haiku" || s.LiveConfig().Profile("api").BaseBranch != "dev" {
		t.Error("a start did not put the settings in force over the file")
	}
	// The other tenant's settings are its own and change nothing here.
	var oth api.SettingsImported
	opCall(t, s, base, "other", "POST", api.PathTenantSettingsImport, api.SettingsImport{YAML: "desk:\n  model: other-model\n", DryRun: true}, &oth)
	if oth.ETag != "v0" {
		t.Fatalf("other dry run = %+v", oth)
	}
	opCall(t, s, base, "other", "POST", api.PathTenantSettingsImport, api.SettingsImport{YAML: "desk:\n  model: other-model\n", ETag: "v0"}, &oth)
	if !oth.Written || oth.Applied || s.LiveConfig().Desk.Model != "haiku" {
		t.Errorf("other tenant's import = %+v, desk %q", oth, s.LiveConfig().Desk.Model)
	}
}

// A change that gives agents more power waits for a confirm; one made against settings
// that changed since is refused.
func TestTenantSettingsSaveConfirmsAndConflicts(t *testing.T) {
	s, base := settingsDaemon(t)
	ch := api.ConfigChange{ETag: "v0", Ops: []api.ConfigOp{{Path: []string{"repos", "api", "autonomy", "push"}, Value: "agent"}}}
	var prev api.ConfigPreview
	if code := opCall(t, s, base, "", "POST", api.PathTenantSettingsPreview, ch, &prev); code != http.StatusOK {
		t.Fatalf("preview: %d", code)
	}
	if len(prev.Risky) != 1 || prev.Risky[0].Path != "repos.api.autonomy.push" || !strings.Contains(prev.Diff, "push: agent") {
		t.Errorf("preview = %+v", prev)
	}
	var refusal api.ConfigRefusal
	if code := opCall(t, s, base, "", "PUT", api.PathTenantSettings, ch, &refusal); code != http.StatusPreconditionRequired || len(refusal.Risky) != 1 {
		t.Fatalf("unconfirmed save: %d %+v", code, refusal)
	}
	ch.Confirm = []string{"repos.api.autonomy.push"}
	var saved api.TenantSettingsSaved
	if code := opCall(t, s, base, "", "PUT", api.PathTenantSettings, ch, &saved); code != http.StatusOK || saved.ETag != "v1" || !saved.Applied {
		t.Fatalf("confirmed save: %d %+v", code, saved)
	}
	if s.LiveConfig().Profile("api").Autonomy.Push != config.Agent {
		t.Error("the save is not in force")
	}
	if code := opCall(t, s, base, "", "PUT", api.PathTenantSettings, ch, nil); code != http.StatusConflict {
		t.Errorf("a save at an old etag: %d", code)
	}
	bad := api.ConfigChange{ETag: "v1", Ops: []api.ConfigOp{{Path: []string{"cluster", "role"}, Value: "controller"}}}
	if code := opCall(t, s, base, "", "PUT", api.PathTenantSettings, bad, nil); code != http.StatusUnprocessableEntity {
		t.Errorf("a machine setting: %d", code)
	}
	// Unsetting the key gives the file's value back.
	un := api.ConfigChange{ETag: "v1", Ops: []api.ConfigOp{{Path: []string{"repos", "api", "autonomy", "push"}, Unset: true}}}
	if code := opCall(t, s, base, "", "PUT", api.PathTenantSettings, un, nil); code != http.StatusOK {
		t.Fatalf("unset: %d", code)
	}
	if s.LiveConfig().Profile("api").Autonomy.Push != config.Human {
		t.Error("unsetting did not give the file's value back")
	}
}

// Settings the file no longer loads under refuse a reload, and the daemon keeps what it
// runs on.
func TestTenantSettingsRefuseABadReload(t *testing.T) {
	s, base := settingsDaemon(t)
	ch := api.ConfigChange{ETag: "v0", Ops: []api.ConfigOp{{Path: []string{"projects", "core", "repos"}, Value: []string{"api"}}}}
	if code := opCall(t, s, base, "", "PUT", api.PathTenantSettings, ch, nil); code != http.StatusOK {
		t.Fatalf("save: %d", code)
	}
	// The file now names the project's repo in another project: two projects claim it.
	if err := os.WriteFile(s.ConfigPath, []byte(settingsFile+"projects:\n  edge:\n    repos: [api]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(s.ConfigPath); err != nil {
		t.Fatalf("the file alone must load for this test: %v", err)
	}
	if err := s.ReloadConfig(context.Background()); err == nil {
		t.Fatal("a reload under settings that no longer load over the file was applied; it must be refused")
	}
	if _, ok := s.LiveConfig().Groups["core"]; !ok {
		t.Error("a refused reload changed the config in force")
	}
}

// Settings stored under the old projects key are renamed to groups when the daemon
// starts, as a save of their own, in every tenant; they are in force either way.
func TestTenantSettingsMigrateProjectsToGroups(t *testing.T) {
	s, _ := settingsDaemon(t)
	ctx := context.Background()
	legacy := "projects:\n  core:\n    repos: [api] # the API\n"
	for _, id := range []int64{store.DefaultTenantID, 2} {
		ss := s.Store.ForTenant(id).(store.SettingsStore)
		if _, err := ss.PutTenantSettings(ctx, legacy, 0, "person"); err != nil {
			t.Fatal(err)
		}
	}
	s.migrateTenantSettings(ctx)
	for _, id := range []int64{store.DefaultTenantID, 2} {
		cur, err := s.Store.ForTenant(id).(store.SettingsStore).TenantSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if cur.Version != 2 || cur.UpdatedBy != SettingsMigratedBy || cur.Doc != "groups:\n  core:\n    repos: [api] # the API\n" {
			t.Errorf("tenant %d: v%d by %q:\n%s", id, cur.Version, cur.UpdatedBy, cur.Doc)
		}
	}
	// Again changes nothing.
	s.migrateTenantSettings(ctx)
	if cur, _ := s.Store.ForTenant(store.DefaultTenantID).(store.SettingsStore).TenantSettings(ctx); cur.Version != 2 {
		t.Errorf("migrated twice: v%d", cur.Version)
	}
	s.startTenantSettings(ctx)
	if got := s.LiveConfig().Groups["core"].Repos; len(got) != 1 || got[0] != "api" {
		t.Errorf("groups in force = %+v", s.LiveConfig().Groups)
	}
}
