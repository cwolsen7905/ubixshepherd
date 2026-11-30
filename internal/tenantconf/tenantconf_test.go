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
projects:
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
	if got := cfg.Projects["core"].Repos; len(got) != 1 || got[0] != "api" {
		t.Errorf("projects = %+v", cfg.Projects)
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
		"projects.core.repos":           FromFile,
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
	if got := strings.Join(paths, " "); got != "daemon.budget defaults projects.core repos.api repos.web" {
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
