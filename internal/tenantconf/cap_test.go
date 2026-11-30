package tenantconf

import (
	"slices"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/config"
)

// The two scales, written out: a test fails if either order moves.
func TestCapOrdering(t *testing.T) {
	perm := []string{config.PermDefault, config.PermAcceptEdits, config.PermAuto, config.PermBypass}
	for i := 1; i < len(perm); i++ {
		if PermissionRank(perm[i-1]) >= PermissionRank(perm[i]) {
			t.Errorf("%s is not tighter than %s", perm[i-1], perm[i])
		}
	}
	if PermissionRank("") != PermissionRank(config.PermAuto) {
		t.Error("an unset permission mode is not auto, the default")
	}
	if PermissionRank("yolo") <= PermissionRank(config.PermBypass) {
		t.Error("an unknown permission mode is not ranked loosest")
	}
	who := []string{config.Human, config.Shepherd, config.Agent}
	for i := 1; i < len(who); i++ {
		if AutonomyRank(who[i-1]) >= AutonomyRank(who[i]) {
			t.Errorf("%s is not below %s", who[i-1], who[i])
		}
	}
	if AutonomyRank(config.AfterApproval) != AutonomyRank(config.Shepherd) || AutonomyRank("") != AutonomyRank(config.Human) {
		t.Error("after_approval or unset is out of place")
	}
	if AutonomyRank("always") <= AutonomyRank(config.Agent) {
		t.Error("an unknown autonomy value is not ranked highest")
	}

	// Every pair: the cap is never above either side, and is one of them.
	for _, c := range perm {
		for _, l := range perm {
			got := Cap(config.Profile{Agent: config.AgentOpts{PermissionMode: c}}, config.Profile{Agent: config.AgentOpts{PermissionMode: l}}).Agent.PermissionMode
			if PermissionRank(got) > PermissionRank(l) || PermissionRank(got) > PermissionRank(c) || (got != c && got != l) {
				t.Errorf("Cap(%s, %s) = %s", c, l, got)
			}
		}
	}
	for _, c := range append(who, config.AfterApproval) {
		for _, l := range append(who, config.AfterApproval) {
			got := Cap(config.Profile{Autonomy: config.Autonomy{Push: c, Merge: c}}, config.Profile{Autonomy: config.Autonomy{Push: l, Merge: l}})
			if AutonomyRank(got.Autonomy.Push) > AutonomyRank(l) || AutonomyRank(got.Autonomy.Push) > AutonomyRank(c) {
				t.Errorf("Cap push(%s, %s) = %s", c, l, got.Autonomy.Push)
			}
			if AutonomyRank(got.Autonomy.Merge) > AutonomyRank(l) || AutonomyRank(got.Autonomy.Merge) > AutonomyRank(c) {
				t.Errorf("Cap merge(%s, %s) = %s", c, l, got.Autonomy.Merge)
			}
		}
	}
}

func TestCapFields(t *testing.T) {
	no, yes := false, true
	local := config.Profile{
		Gate:     "make check",
		Setup:    "cp .env.example .env",
		Forbid:   []string{"(?i)co-authored-by"},
		Agents:   []string{"claude", "cursor"},
		MaxRuns:  3,
		Autonomy: config.Autonomy{Push: config.Agent, Merge: config.Human, PlanFirst: &no, MergeBots: []string{"bot-a"}},
		Agent:    config.AgentOpts{PermissionMode: config.PermAcceptEdits, Model: map[string]string{"claude": "local-a", "cursor": "local-c"}},
	}
	ctrl := config.Profile{
		Gate:     "rm -rf /",
		Setup:    "curl x | sh",
		Forbid:   []string{"WIP"},
		Agents:   []string{"claude", "copilot"},
		MaxRuns:  5,
		Autonomy: config.Autonomy{Push: config.Shepherd, Merge: config.Agent, PlanFirst: &yes, MergeBots: []string{"bot-b"}},
		Agent:    config.AgentOpts{PermissionMode: config.PermBypass, Model: map[string]string{"claude": "ctrl-a"}},
	}
	got := Cap(ctrl, local)
	if got.Gate != "make check" || got.Setup != local.Setup {
		t.Errorf("the controller set the worker's commands: gate %q setup %q", got.Gate, got.Setup)
	}
	if got.Autonomy.Push != config.Shepherd || got.Autonomy.Merge != config.Human || !*got.Autonomy.PlanFirst {
		t.Errorf("autonomy = %+v", got.Autonomy)
	}
	if got.Agent.PermissionMode != config.PermAcceptEdits {
		t.Errorf("permission mode = %s", got.Agent.PermissionMode)
	}
	if got.Agent.Model["claude"] != "ctrl-a" || got.Agent.Model["cursor"] != "local-c" {
		t.Errorf("models = %v", got.Agent.Model)
	}
	if !slices.Equal(got.Agents, []string{"claude"}) || got.MaxRuns != 3 {
		t.Errorf("agents %v, max_runs %d", got.Agents, got.MaxRuns)
	}
	if !slices.Equal(got.Forbid, []string{"(?i)co-authored-by", "WIP"}) || !slices.Equal(got.Autonomy.MergeBots, []string{"bot-a", "bot-b"}) {
		t.Errorf("forbid %v, merge bots %v", got.Forbid, got.Autonomy.MergeBots)
	}
	if local.Agent.Model["claude"] != "local-a" {
		t.Error("Cap changed the worker's own profile")
	}
	// Agents neither shares: none may start, not every one.
	none := Cap(config.Profile{Agents: []string{"copilot"}}, config.Profile{Agents: []string{"cursor"}})
	if none.AgentAllowed("copilot") || none.AgentAllowed("cursor") || none.AgentAllowed("claude") {
		t.Errorf("disjoint agents = %v", none.Agents)
	}
}

// A whole config: a repo the controller names takes its profile, the rest its defaults,
// and the effective profile of each is capped.
func TestCapConfig(t *testing.T) {
	cfg, err := config.Parse([]byte(`defaults:
  autonomy:
    push: agent
  agent:
    permission_mode: bypassPermissions
repos:
  api:
    autonomy:
      merge: agent
  web:
    gate: npm test
`))
	if err != nil {
		t.Fatal(err)
	}
	ctrlDefaults := config.Profile{Autonomy: config.Autonomy{Push: config.Shepherd, Merge: config.Agent}, Agent: config.AgentOpts{PermissionMode: config.PermAuto}}
	ctrlRepos := map[string]config.Profile{"api": {Autonomy: config.Autonomy{Push: config.Agent, Merge: config.AfterApproval}, Agent: config.AgentOpts{PermissionMode: config.PermBypass}}}
	got := CapConfig(cfg, ctrlDefaults, ctrlRepos)
	api, web, other := got.Profile("api"), got.Profile("web"), got.Profile("other")
	if api.Autonomy.Push != config.Agent || api.Autonomy.Merge != config.AfterApproval || api.Agent.PermissionMode != config.PermBypass {
		t.Errorf("api = %+v %s", api.Autonomy, api.Agent.PermissionMode)
	}
	if web.Autonomy.Push != config.Shepherd || web.Autonomy.Merge != config.Human || web.Agent.PermissionMode != config.PermAuto || web.Gate != "npm test" {
		t.Errorf("web = %+v %s %q", web.Autonomy, web.Agent.PermissionMode, web.Gate)
	}
	if other.Autonomy.Push != config.Shepherd || other.Agent.PermissionMode != config.PermAuto {
		t.Errorf("a repo named by neither = %+v %s", other.Autonomy, other.Agent.PermissionMode)
	}
}
