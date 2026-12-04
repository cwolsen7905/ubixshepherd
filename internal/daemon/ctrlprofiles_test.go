package daemon

import (
	"context"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// An action carries the tenant's repo profile from the controller's store; the worker runs
// on it capped by its own config, keeps it for a restart, and drops it when the tenant
// keeps no settings any more.
func TestActionCarriesTheTenantsProfileCappedOnTheWorker(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	// The worker's own config allows Shepherd to push and edits without asking, and no more.
	local := config.Default()
	local.Cluster = w.s.LiveConfig().Cluster
	local.Defaults.Autonomy.Push = config.Shepherd
	local.Defaults.Agent.PermissionMode = config.PermAcceptEdits
	local.Defaults.Gate = "true"
	w.s.applyConfig(local)
	linkAs(t, h, w.node, "work")

	put := func(doc string) {
		t.Helper()
		ss := h.s.Store.ForTenant(store.DefaultTenantID).(store.SettingsStore)
		cur, err := ss.TenantSettings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ss.PutTenantSettings(context.Background(), doc, cur.Version, "olive"); err != nil {
			t.Fatal(err)
		}
	}
	act := func(name string) {
		t.Helper()
		code, got, raw := h.act("", "", "work", api.PathLanes, fold.OpenRequest{RepoID: w.repo, Name: name, Scope: []string{name + "/**"}}, "")
		if code != 200 || got.Status != 200 {
			t.Fatalf("open lane %s: %d %s", name, code, raw)
		}
	}

	// The tenant asks for more than the worker allows: the agent pushes and bypasses
	// permissions. The worker takes the lower of each, and the controller's model.
	put("repos:\n  gitlab.example.com/g/app:\n    autonomy:\n      push: agent\n      merge: agent\n    agent:\n      permission_mode: bypassPermissions\n      model:\n        claude: ctrl-model\n    gate: rm -rf /\n")
	act("feat-a")
	app := w.s.LiveConfig().Profile("app")
	if app.Autonomy.Push != config.Shepherd || app.Autonomy.Merge != config.Human || app.Agent.PermissionMode != config.PermAcceptEdits {
		t.Errorf("capped profile = push %s, merge %s, mode %s", app.Autonomy.Push, app.Autonomy.Merge, app.Agent.PermissionMode)
	}
	if app.Agent.Model["claude"] != "ctrl-model" || app.Gate != "true" {
		t.Errorf("model %v, gate %q: the model is the controller's and the gate the worker's", app.Agent.Model, app.Gate)
	}

	// The tenant asks for less: the worker takes it.
	put("defaults:\n  autonomy:\n    push: human\n  agent:\n    permission_mode: default\n")
	act("feat-b")
	app = w.s.LiveConfig().Profile("app")
	if app.Autonomy.Push != config.Human || app.Agent.PermissionMode != config.PermDefault {
		t.Errorf("lowered profile = push %s, mode %s", app.Autonomy.Push, app.Agent.PermissionMode)
	}
	if w.s.Runner.Conf().Profile("app").Autonomy.Push != config.Human {
		t.Error("the runner does not run on the capped profile")
	}
	// A reload of the worker's own config keeps the cap.
	w.s.applyConfig(local)
	if w.s.LiveConfig().Profile("app").Autonomy.Push != config.Human {
		t.Error("a reload of the worker's config dropped the controller's profile")
	}
	// A restart takes up the kept profiles.
	w.s.ctrlMu.Lock()
	w.s.ctrlHeld = nil
	w.s.ctrlMu.Unlock()
	w.s.applyConfig(local)
	if w.s.LiveConfig().Profile("app").Autonomy.Push != config.Shepherd {
		t.Fatal("clearing the profiles did not give the worker's own config back")
	}
	w.s.loadProfiles(context.Background())
	if w.s.LiveConfig().Profile("app").Autonomy.Push != config.Human {
		t.Error("the kept profiles were not taken up again")
	}

	// Profiles are held by tenant: another tenant's (held from before) are not replaced
	// or cleared by this tenant's, and still cap the worker.
	if got := w.s.sortedTenants(); len(got) != 1 || got[0] != w.s.linkTenant() {
		t.Fatalf("held tenants = %v, want the link's (%s)", got, w.s.linkTenant())
	}
	w.s.ctrlMu.Lock()
	w.s.ctrlHeld["elsewhere"] = api.LinkProfiles{Tenant: "elsewhere", Defaults: api.LinkProfile{Push: config.Shepherd, PlanFirst: true, PermissionMode: config.PermAuto}}
	w.s.ctrlMu.Unlock()
	// A frame naming a tenant other than the link's is refused and changes nothing.
	if err := w.s.takeProfiles(context.Background(), &api.LinkProfiles{Tenant: "elsewhere"}); err == nil {
		t.Error("profiles for a tenant other than the link's were taken")
	}

	// The tenant keeps no settings any more: its profiles go, the other tenant's stay.
	put("")
	act("feat-c")
	if got := w.s.sortedTenants(); len(got) != 1 || got[0] != "elsewhere" {
		t.Errorf("held tenants after the link's tenant cleared = %v", got)
	}
	w.s.ctrlMu.Lock()
	w.s.ctrlHeld = nil
	w.s.ctrlMu.Unlock()
	w.s.applyConfig(local)
	if w.s.LiveConfig().Profile("app").Autonomy.Push != config.Shepherd {
		t.Error("the worker still runs on profiles the controller no longer sends")
	}
}

// Settings that do not load refuse the action at the controller: a worker never runs on
// less than the person set.
func TestActionRefusedWhenTheTenantsSettingsDoNotLoad(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	ss := h.s.Store.ForTenant(store.DefaultTenantID).(store.SettingsStore)
	if _, err := ss.PutTenantSettings(context.Background(), "repos:\n  app:\n    autonomy:\n      push: sometimes\n", 0, "olive"); err != nil {
		t.Fatal(err)
	}
	code, _, raw := h.act("", "", "work", api.PathLanes, fold.OpenRequest{RepoID: w.repo, Name: "feat-x", Scope: []string{"src/**"}}, "")
	if code != 409 {
		t.Errorf("an action with settings that do not load: %d %s", code, raw)
	}
}
