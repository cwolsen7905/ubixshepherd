package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const twoRepos = "repos:\n  a: {}\n  b: {}\n  c: {}\n"

func TestGroupDefaults(t *testing.T) {
	c, err := Parse([]byte("daemon:\n  budget: 7.5\n" + twoRepos + "groups:\n  p:\n    repos: [a, b]\n"))
	if err != nil {
		t.Fatal(err)
	}
	p := c.Group("p")
	if p.Budget.Amount == nil || *p.Budget.Amount != 7.5 || p.Budget.Period != PeriodDay || p.Budget.Cap != CapHard ||
		p.MaxAge() != DefaultBriefMaxAge || p.BriefMaxAge != "30d" || len(p.Caches) != 0 || len(p.Intake) != 0 {
		t.Errorf("defaults = %+v", p)
	}
	if c.Groups["p"].Budget.Amount != nil || c.Groups["p"].Budget.Cap != "" {
		t.Errorf("Group changed the stored entry: %+v", c.Groups["p"].Budget)
	}
	if name, ok := c.GroupOf("b"); !ok || name != "p" {
		t.Errorf("GroupOf(b) = %q %v", name, ok)
	}
	if name, ok := c.GroupOf("c"); ok {
		t.Errorf("repo c is in %q, want none", name)
	}
	if d := Default(); d.Daemon.BudgetCapMode() != CapHard || d.Desk.BudgetCapMode() != CapHard || d.Desk.Budget != nil {
		t.Errorf("workspace and desk defaults = %+v %+v", d.Daemon, d.Desk)
	}
}

func TestGroupSet(t *testing.T) {
	c, err := Parse([]byte(`
daemon:
  budget: 20
  budget_cap: soft
desk:
  budget: 3
  budget_cap: hard
repos:
  a: {}
  b: {}
  tools: {}
groups:
  one:
    repos: [a]
    brief_max_age: 12h
    budget: {amount: 0, period: month, cap: soft}
    caches:
      - path: ~/build/cache
        made_by: tools:build/make.sh
        note: rebuild it
    intake:
      - from: "*"
        kind: [bug, feature]
        evidence: [failing_test, log]
        touches: [tests]
        decide: auto
      - from: two
        kind: notice
        decide: refuse
        why: no
  two:
    repos: [b]
    budget: {amount: 4.5}
`))
	if err != nil {
		t.Fatal(err)
	}
	one := c.Group("one")
	if one.MaxAge() != 12*time.Hour || *one.Budget.Amount != 0 || one.Budget.Period != PeriodMonth || one.Budget.Cap != CapSoft {
		t.Errorf("one = %+v", one)
	}
	if r := one.Intake[0]; len(r.Kind) != 2 || r.Kind[1] != "feature" || r.Decide != DecideAuto || len(r.Evidence) != 2 {
		t.Errorf("rule 0 = %+v", r)
	}
	if r := one.Intake[1]; len(r.Kind) != 1 || r.Kind[0] != "notice" || r.From != "two" || r.Why != "no" {
		t.Errorf("rule 1 = %+v", r)
	}
	if repo, path, ok := one.Caches[0].Recipe(); !ok || repo != "tools" || path != "build/make.sh" {
		t.Errorf("recipe = %q %q %v", repo, path, ok)
	}
	if two := c.Group("two"); *two.Budget.Amount != 4.5 || two.Budget.Period != PeriodDay || two.Budget.Cap != CapHard {
		t.Errorf("two = %+v", two)
	}
	if c.Daemon.BudgetCapMode() != CapSoft || c.Desk.BudgetCapMode() != CapHard || *c.Desk.Budget != 3 {
		t.Errorf("workspace and desk = %+v %+v", c.Daemon, c.Desk)
	}
}

func TestGroupMembersNeedNoReposEntry(t *testing.T) {
	c, err := Parse([]byte(`defaults:
  base_branch: dev
groups:
  p:
    repos: [api, web]
    caches:
      - {path: /x, made_by: "tools:build.sh"}
`))
	if err != nil {
		t.Fatalf("members without a repos entry: %v", err)
	}
	if name, ok := c.GroupOf("api"); !ok || name != "p" {
		t.Errorf("GroupOf(api) = %q %v", name, ok)
	}
	if got := c.Profile("api").BaseBranch; got != "dev" {
		t.Errorf("a member with no entry uses the defaults profile: base_branch = %q", got)
	}
	// One group at most still holds for a name with no entry.
	_, err = Parse([]byte("groups:\n  p:\n    repos: [api]\n  q:\n    repos: [api]\n"))
	if err == nil || !strings.Contains(err.Error(), `"api" is already in group "p"`) {
		t.Errorf("a name in two groups: %v", err)
	}
}

func TestGroupRejects(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"empty member":          {"groups:\n  p:\n    repos: [\"\"]\n", "groups.p.repos: empty repo name"},
		"repo in two groups":    {"groups:\n  p:\n    repos: [a]\n  q:\n    repos: [a, b]\n", `groups.q.repos: "a" is already in group "p"`},
		"repo listed twice":     {"groups:\n  p:\n    repos: [a, a]\n", `"a" is listed twice`},
		"bad cap":               {"groups:\n  p:\n    budget: {cap: firm}\n", "groups.p.budget.cap"},
		"bad period":            {"groups:\n  p:\n    budget: {period: week}\n", "groups.p.budget.period"},
		"negative amount":       {"groups:\n  p:\n    budget: {amount: -1}\n", "groups.p.budget.amount"},
		"bad age":               {"groups:\n  p:\n    brief_max_age: soon\n", "groups.p.brief_max_age"},
		"zero age":              {"groups:\n  p:\n    brief_max_age: 0d\n", "groups.p.brief_max_age"},
		"negative age":          {"groups:\n  p:\n    brief_max_age: -3d\n", "groups.p.brief_max_age"},
		"made_by no colon":      {"groups:\n  p:\n    caches: [{path: /x, made_by: a}]\n", "groups.p.caches[0].made_by"},
		"made_by empty path":    {"groups:\n  p:\n    caches: [{path: /x, made_by: \"a:\"}]\n", "groups.p.caches[0].made_by"},
		"made_by empty repo":    {"groups:\n  p:\n    caches: [{path: /x, made_by: \":tools/x.sh\"}]\n", "groups.p.caches[0].made_by"},
		"cache no path":         {"groups:\n  p:\n    caches: [{made_by: \"a:x.sh\"}]\n", "groups.p.caches[0].path"},
		"decide":                {"groups:\n  p:\n    intake: [{from: \"*\", decide: maybe}]\n", "groups.p.intake[0].decide"},
		"decide missing":        {"groups:\n  p:\n    intake: [{from: \"*\"}]\n", "groups.p.intake[0].decide"},
		"unknown sender":        {"groups:\n  p:\n    intake: [{from: nobody, decide: hold}]\n", "groups.p.intake[0].from"},
		"no sender":             {"groups:\n  p:\n    intake: [{decide: hold}]\n", "groups.p.intake[0].from"},
		"bad kind":              {"groups:\n  p:\n    intake: [{from: \"*\", kind: chore, decide: hold}]\n", "groups.p.intake[0].kind"},
		"bad evidence":          {"groups:\n  p:\n    intake: [{from: \"*\", evidence: [vibes], decide: hold}]\n", "groups.p.intake[0].evidence"},
		"bad touches":           {"groups:\n  p:\n    intake: [{from: \"*\", touches: [everything], decide: auto}]\n", "groups.p.intake[0].touches"},
		"unknown group key":     {"groups:\n  p:\n    members: [a]\n", "members"},
		"unknown budget key":    {"groups:\n  p:\n    budget: {limit: 3}\n", "limit"},
		"group name star":       {"groups:\n  \"*\": {}\n", "not a group name"},
		"group name spaced":     {"groups:\n  \"my group\": {}\n", "not a group name"},
		"workspace bad cap":     {"daemon:\n  budget_cap: firm\n", "daemon.budget_cap"},
		"desk bad cap":          {"desk:\n  budget_cap: firm\n", "desk.budget_cap"},
		"desk negative budget":  {"desk:\n  budget: -2\n", "desk.budget"},
		"desk budget not a num": {"desk:\n  budget: lots\n", "cannot unmarshal"},
	}
	for name, tc := range cases {
		_, err := Parse([]byte(twoRepos + tc.in))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestGroupAges(t *testing.T) {
	for in, want := range map[string]time.Duration{"30d": 30 * 24 * time.Hour, "1d": 24 * time.Hour, "36h": 36 * time.Hour, "90m": 90 * time.Minute} {
		c, err := Parse([]byte(twoRepos + "groups:\n  p:\n    brief_max_age: " + in + "\n"))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := c.Group("p").MaxAge(); got != want {
			t.Errorf("brief_max_age %s = %v, want %v", in, got, want)
		}
	}
}

func TestGroupsReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(twoRepos + "groups:\n  p:\n    repos: [a]\n    budget: {amount: 5}\n")
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if *c.Group("p").Budget.Amount != 5 {
		t.Fatalf("first load = %+v", c.Group("p"))
	}
	write(twoRepos + "groups:\n  p:\n    repos: [a, b]\n    budget: {amount: 9, cap: soft}\n")
	c, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Group("p"); *p.Budget.Amount != 9 || p.Budget.Cap != CapSoft || len(p.Repos) != 2 {
		t.Errorf("reload = %+v", p)
	}
	// A bad edit is an error, so the daemon keeps the config it has.
	write(twoRepos + "groups:\n  p:\n    repos: [a]\n  q:\n    repos: [a]\n")
	if _, err := Load(path); err == nil {
		t.Error("a repo in two groups loaded")
	}
}

func TestBriefSource(t *testing.T) {
	c, err := Parse([]byte(twoRepos + "groups:\n  p:\n    repos: [a]\n    brief_source: {repo: docs}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Group("p").BriefSource.FilePath("p"); got != "groups/p/brief.md" {
		t.Errorf("default path = %q", got)
	}
	for _, bad := range []string{"{}", "{repo: docs, path: ../x.md}", "{repo: docs, path: /etc/x}"} {
		if _, err := Parse([]byte(twoRepos + "groups:\n  p:\n    repos: [a]\n    brief_source: " + bad + "\n")); err == nil {
			t.Errorf("brief_source %s accepted", bad)
		}
	}
}

func TestLegacyProjectsKey(t *testing.T) {
	c, warns, err := ParseWarn([]byte(twoRepos + "projects:\n  p:\n    repos: [a]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Groups["p"].Repos; len(got) != 1 || got[0] != "a" {
		t.Errorf("projects not read as groups: %+v", c.Groups)
	}
	if c.LegacyGroups != nil {
		t.Errorf("the old key stayed set: %+v", c.LegacyGroups)
	}
	if !slices.Contains(warns, GroupsKeyWarning) {
		t.Errorf("no warning naming groups: %q", warns)
	}
	if _, err := Parse([]byte(twoRepos + "groups:\n  p:\n    repos: [a]\nprojects:\n  q:\n    repos: [b]\n")); err == nil || !strings.Contains(err.Error(), "both set") {
		t.Errorf("groups and projects together: %v", err)
	}
	_, warns, err = ParseWarn([]byte(twoRepos + "groups:\n  p:\n    repos: [a]\n"))
	if err != nil || slices.Contains(warns, GroupsKeyWarning) {
		t.Errorf("groups alone: %v, %q", err, warns)
	}
}

func TestLegacyBriefPath(t *testing.T) {
	if got := (BriefSource{Repo: "docs"}).LegacyFilePath("p"); got != "projects/p/brief.md" {
		t.Errorf("legacy default = %q", got)
	}
	if got := (BriefSource{Repo: "docs", Path: "x/{name}.md"}).LegacyFilePath("p"); got != "" {
		t.Errorf("an explicit path has a legacy fallback: %q", got)
	}
}
