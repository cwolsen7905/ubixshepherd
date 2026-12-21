package tenantconf

import (
	"errors"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/configedit"
)

const file = `daemon:
  listen: 127.0.0.1:0
  budget: 20
defaults:
  gate: make check
  autonomy:
    push: shepherd
repos:
  api:
    gate: make test
    agent:
      model:
        claude: opus
        copilot: gpt
  web:
    tags: reserved
groups:
  core:
    repos: [api]
`

// The store overrides the file per key: a mapping merges key by key, any other value is
// replaced whole, and what the store leaves out keeps the file's value.
func TestComposeStoreOverridesFilePerKey(t *testing.T) {
	over := `defaults:
  autonomy:
    merge: after_approval
repos:
  api:
    agent:
      model:
        claude: sonnet
  new:
    gate: go test ./...
daemon:
  budget: 7
`
	cfg, err := Compose([]byte(file), []byte(over))
	if err != nil {
		t.Fatal(err)
	}
	api := cfg.Profile("api")
	if api.Gate != "make test" || api.Agent.Model["claude"] != "sonnet" || api.Agent.Model["copilot"] != "gpt" {
		t.Errorf("api = gate %q, models %v", api.Gate, api.Agent.Model)
	}
	if api.Autonomy.Push != config.Shepherd || api.Autonomy.Merge != config.AfterApproval {
		t.Errorf("api autonomy = %+v", api.Autonomy)
	}
	if cfg.Profile("new").Gate != "go test ./..." || cfg.Profile("web").Tags != config.TagsReserved {
		t.Errorf("new and web = %+v, %+v", cfg.Profile("new"), cfg.Profile("web"))
	}
	if *cfg.Daemon.Budget != 7 || cfg.Daemon.Listen != "127.0.0.1:0" {
		t.Errorf("daemon = %+v", cfg.Daemon)
	}
	if got := cfg.Groups["core"].Repos; len(got) != 1 || got[0] != "api" {
		t.Errorf("groups = %+v", cfg.Groups)
	}
	o, err := Origins([]byte(file), []byte(over))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"repos.api.agent.model.claude":  FromTenant,
		"repos.api.agent.model.copilot": FromFile,
		"repos.api.gate":                FromFile,
		"repos.new.gate":                FromTenant,
		"defaults.autonomy.push":        FromFile,
		"defaults.autonomy.merge":       FromTenant,
		"daemon.budget":                 FromTenant,
		"groups.core.repos":             FromFile,
	} {
		if o[path] != want {
			t.Errorf("origin of %s = %q, want %q", path, o[path], want)
		}
	}
	if _, ok := o["daemon.listen"]; ok {
		t.Error("the machine's daemon.listen has an origin in the tenant's view")
	}
	// No settings: the file alone, as before.
	plain, err := Compose([]byte(file), nil)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := config.Parse([]byte(file))
	if plain.Profile("api").Agent.Model["claude"] != want.Profile("api").Agent.Model["claude"] || len(plain.Repos) != len(want.Repos) {
		t.Error("composing with no settings is not the file")
	}
}

func TestCheckRefusesTheMachinesSections(t *testing.T) {
	for _, doc := range []string{"cluster:\n  role: controller\n", "daemon:\n  listen: 0.0.0.0:1\n", "web: {}\n"} {
		if err := Check([]byte(doc)); err == nil {
			t.Errorf("Check(%q) = nil", doc)
		}
		if _, err := Compose(nil, []byte(doc)); err == nil {
			t.Errorf("Compose(%q) = nil", doc)
		}
	}
	if _, _, err := Edit(nil, nil, []configedit.Op{{Path: []string{"cluster", "role"}, Value: "controller"}}); err == nil {
		t.Error("Edit set cluster.role")
	}
	if err := Check([]byte("daemon:\n  budget: 3\nrepos: {}\n")); err != nil {
		t.Errorf("Check of a budget = %v", err)
	}
}

// Import is one change per entry, takes only a tenant's sections, and a second import
// of the same file writes nothing new.
func TestImportIsIdempotent(t *testing.T) {
	ops, skipped, err := Import([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(skipped, ",") != "daemon.listen" {
		t.Errorf("skipped = %v", skipped)
	}
	var paths []string
	for _, o := range ops {
		paths = append(paths, strings.Join(o.Path, "."))
	}
	if got := strings.Join(paths, " "); got != "daemon.budget defaults groups.core repos.api repos.web" {
		t.Errorf("ops = %s", got)
	}
	existing := []byte("repos:\n  keep:\n    gate: x\n  api:\n    gate: old\n")
	once, _, err := Edit(nil, existing, ops)
	if err != nil {
		t.Fatal(err)
	}
	twice, _, err := Edit(nil, once, ops)
	if err != nil {
		t.Fatal(err)
	}
	if string(once) != string(twice) {
		t.Errorf("a second import changed the settings:\n%s\n--\n%s", once, twice)
	}
	cfg, err := Compose(nil, once)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profile("api").Gate != "make test" || cfg.Profile("keep").Gate != "x" {
		t.Errorf("after import: api %q, keep %q", cfg.Profile("api").Gate, cfg.Profile("keep").Gate)
	}
	if _, _, err := Import([]byte("repos:\n  api:\n    autonomy:\n      push: sometimes\n")); err == nil {
		t.Error("Import of an invalid file = nil")
	}
}

func TestEditValidatesTheComposedConfig(t *testing.T) {
	_, _, err := Edit([]byte(file), nil, []configedit.Op{{Path: []string{"repos", "api", "autonomy", "push"}, Value: "sometimes"}})
	var ve *configedit.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("an invalid value = %v", err)
	}
	out, _, err := Edit([]byte(file), []byte("repos:\n  api:\n    gate: x\n"), []configedit.Op{{Path: []string{"repos", "api"}, Unset: true}})
	if err != nil || out != nil {
		t.Fatalf("unsetting the only entry = %q, %v", out, err)
	}
	if got := Entries([]byte("repos:\n  b: {}\n  a: {}\ndesk:\n  model: m\ndaemon:\n  budget: 1\n")); strings.Join(got, " ") != "daemon.budget desk repos.a repos.b" {
		t.Errorf("Entries = %v", got)
	}
}

// Settings stored before groups were named groups still say projects: they compose,
// edit and import as groups, a document with both is refused, and Migrate renames the
// key keeping its entries and comments.
func TestLegacyProjectsKey(t *testing.T) {
	legacyFile := strings.Replace(file, "groups:", "projects:", 1)
	stored := "# kept\nprojects:\n  ops:\n    repos: [web] # the site\n"
	for _, base := range []string{file, legacyFile} {
		cfg, err := Compose([]byte(base), []byte(stored))
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.Groups["core"].Repos) != 1 || len(cfg.Groups["ops"].Repos) != 1 {
			t.Errorf("groups = %+v", cfg.Groups)
		}
		origins, err := Origins([]byte(base), []byte(stored))
		if err != nil {
			t.Fatal(err)
		}
		if origins["groups.ops.repos"] != FromTenant || origins["groups.core.repos"] != FromFile {
			t.Errorf("origins = %v", origins)
		}
	}
	if err := Check([]byte("groups: {a: {}}\nprojects: {b: {}}\n")); err == nil || !strings.Contains(err.Error(), "both set") {
		t.Errorf("both keys: %v", err)
	}
	out, _, err := Edit([]byte(file), []byte(stored), []configedit.Op{{Path: []string{"groups", "ops", "brief_max_age"}, Value: "10d"}})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(out); strings.Contains(s, "projects") || !strings.Contains(s, "groups:") || !strings.Contains(s, "# the site") {
		t.Errorf("edited:\n%s", s)
	}
	out, _, err = Edit([]byte(file), []byte(""), []configedit.Op{{Path: []string{"projects", "ops"}, Value: map[string]any{"repos": []any{"web"}}}})
	if err != nil || !strings.Contains(string(out), "groups:") || strings.Contains(string(out), "projects") {
		t.Errorf("an op on projects: %v\n%s", err, out)
	}
	ops, _, err := Import([]byte(legacyFile))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, op := range ops {
		paths = append(paths, strings.Join(op.Path, "."))
	}
	if !strings.Contains(strings.Join(paths, " "), "groups.core") {
		t.Errorf("import of a legacy file = %v", paths)
	}
	m, changed, err := Migrate([]byte(stored))
	if err != nil || !changed {
		t.Fatalf("migrate: %v %v", changed, err)
	}
	if s := string(m); s != "# kept\ngroups:\n  ops:\n    repos: [web] # the site\n" {
		t.Errorf("migrated:\n%s", s)
	}
	if _, changed, _ := Migrate(m); changed {
		t.Error("a migrated document migrated again")
	}
	if got := Entries([]byte(stored)); strings.Join(got, " ") != "groups.ops" {
		t.Errorf("entries = %v", got)
	}
}

// A tenant names its primary worker, for every repo or one, and nothing else of the
// cluster; the composed config carries it and Graft keeps it over the machine's.
func TestTenantSetsItsPrimaryWorker(t *testing.T) {
	doc := []byte("cluster:\n  primary_worker: macbook\nrepos:\n  api:\n    primary_worker: build-1\n")
	if err := Check(doc); err != nil {
		t.Fatalf("Check of a primary worker = %v", err)
	}
	cfg, err := Compose(nil, doc)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PrimaryWorker("api") != "build-1" || cfg.PrimaryWorker("web") != "macbook" {
		t.Errorf("primary workers: api %q, web %q", cfg.PrimaryWorker("api"), cfg.PrimaryWorker("web"))
	}
	machine := config.Default()
	machine.Cluster.Role, machine.Cluster.PrimaryWorker = config.ClusterRoleController, "machine-one"
	if g := Graft(machine, cfg); g.Cluster.PrimaryWorker != "macbook" || !g.Cluster.IsController() {
		t.Errorf("Graft: %+v", g.Cluster)
	}
	if err := Check([]byte("cluster:\n  primary_worker: macbook\n  role: controller\n")); err == nil {
		t.Error("Check let a tenant set cluster.role beside its primary worker")
	}
	if _, err := Compose(nil, []byte("cluster:\n  primary_worker: Not_A_Name\n")); err == nil {
		t.Error("Compose took a primary worker that is no worker's name")
	}
}
