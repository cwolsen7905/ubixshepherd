package tenantconf

import (
	"maps"
	"slices"

	"github.com/ubixsys/ubixshepherd/internal/config"
)

// The cap: a worker runs a repo on the profile its controller sends for the tenant, but
// never with more autonomy, or a looser permission mode, than its own config allows. Each
// ordered setting takes the lower of the two on its scale; the rest is defined field by
// field in Cap.
//
// PermissionRank orders agent.permission_mode from the tightest to the loosest: default
// asks for every tool, acceptEdits allows edits only, auto allows what its checks pass,
// and bypassPermissions allows everything.
//
// AutonomyRank orders autonomy.push, merge, tag and deploy by who may act unasked: the
// person alone, then Shepherd after its checks (shepherd, and after_approval for merge),
// then the agent.
//
// A value either scale does not know ranks above every value it knows, so it never wins
// against a known one: an unknown mode from a newer controller is capped to the worker's.

// PermissionRank is the rank of a permission mode on the scale above.
func PermissionRank(mode string) int {
	switch mode {
	case config.PermDefault:
		return 0
	case config.PermAcceptEdits:
		return 1
	case config.PermAuto, "":
		return 2
	case config.PermBypass:
		return 3
	}
	return 4
}

// AutonomyRank is the rank of an autonomy value on the scale above. "" is the person's.
func AutonomyRank(who string) int {
	switch who {
	case config.Human, "":
		return 0
	case config.Shepherd, config.AfterApproval:
		return 1
	case config.Agent:
		return 2
	}
	return 3
}

func lower(rank func(string) int, ctrl, local string) string {
	if rank(ctrl) <= rank(local) {
		return ctrl
	}
	return local
}

// Controlled names the profile fields a controller sends and Cap applies: the rest of a
// repo's profile (its gate and setup commands, base branch, worktree root, standards,
// brief) stays the worker's own, as commands run on the worker's machine.
var Controlled = []string{
	"autonomy.push", "autonomy.merge", "autonomy.tag", "autonomy.deploy", "autonomy.plan_first", "autonomy.merge_bots",
	"agent.permission_mode", "agent.model", "agent.effort", "agents", "max_runs", "forbid",
}

// Cap is the profile a worker runs a repo on, given the controller's profile for it
// (ctrl) and the worker's own effective one (local):
//
//   - autonomy.push, merge, tag and deploy: the lower of the two on AutonomyRank;
//   - autonomy.plan_first: on when either has it on (unset is on);
//   - autonomy.merge_bots and forbid: both lists, so neither loses a guard;
//   - agent.permission_mode: the lower of the two on PermissionRank;
//   - agent.model and agent.effort: the controller's choice for an agent it names, the
//     worker's for the rest (a model still has to pass the worker's model rules);
//   - agents: those both allow (an empty list allows all, so the other's applies);
//   - max_runs: the smaller of the two that are set.
//
// Every other field is local's.
func Cap(ctrl, local config.Profile) config.Profile {
	out := local
	a, c := local.Autonomy, ctrl.Autonomy
	out.Autonomy.Push = lower(AutonomyRank, c.Push, a.Push)
	out.Autonomy.Merge = lower(AutonomyRank, c.Merge, a.Merge)
	out.Autonomy.Tag = lower(AutonomyRank, c.Tag, a.Tag)
	out.Autonomy.Deploy = lower(AutonomyRank, c.Deploy, a.Deploy)
	plan := planFirst(c.PlanFirst) || planFirst(a.PlanFirst)
	out.Autonomy.PlanFirst = &plan
	out.Autonomy.MergeBots = union(a.MergeBots, c.MergeBots)
	out.Forbid = union(local.Forbid, ctrl.Forbid)
	out.Agent.PermissionMode = lower(PermissionRank, ctrl.Agent.PermissionMode, local.Agent.PermissionMode)
	out.Agent.Model = over(local.Agent.Model, ctrl.Agent.Model)
	out.Agent.Effort = over(local.Agent.Effort, ctrl.Agent.Effort)
	switch {
	case len(ctrl.Agents) == 0:
	case len(local.Agents) == 0:
		out.Agents = slices.Clone(ctrl.Agents)
	default:
		both := []string{}
		for _, ag := range local.Agents {
			if slices.Contains(ctrl.Agents, ag) {
				both = append(both, ag)
			}
		}
		out.Agents = both
		if len(both) == 0 {
			// Nothing both allow: no agent may start, rather than every one.
			out.Agents = []string{"none"}
		}
	}
	if ctrl.MaxRuns > 0 && (local.MaxRuns == 0 || ctrl.MaxRuns < local.MaxRuns) {
		out.MaxRuns = ctrl.MaxRuns
	}
	return out
}

func planFirst(p *bool) bool { return p == nil || *p }

func union(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return a
	}
	out := slices.Clone(a)
	for _, v := range b {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func over(base, top map[string]string) map[string]string {
	if len(top) == 0 {
		return base
	}
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	maps.Copy(out, top)
	return out
}

// CapConfig is cfg with every repo profile capped (Cap) by the controller's: a repo the
// controller names by its own profile, any other by the controller's defaults.
func CapConfig(cfg config.Config, ctrlDefaults config.Profile, ctrlRepos map[string]config.Profile) config.Config {
	out := cfg
	out.Defaults = Cap(ctrlDefaults, cfg.Defaults)
	out.Repos = map[string]config.Profile{}
	names := map[string]bool{}
	for n := range cfg.Repos {
		names[n] = true
	}
	for n := range ctrlRepos {
		names[n] = true
	}
	for n := range names {
		ctrl, ok := ctrlRepos[n]
		if !ok {
			ctrl = ctrlDefaults
		}
		out.Repos[n] = Cap(ctrl, cfg.Profile(n))
	}
	return out
}
