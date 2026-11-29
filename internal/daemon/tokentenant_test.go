package daemon

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// mintTurn is a desk token for a turn of no workspace, as tests before workspaces had one.
func (s *Server) mintTurn(human bool, session string, turn int64) (string, error) {
	return s.MintDeskTurn(desk.TokenFor{Human: human, Session: session, Turn: turn})
}

// workerFor is a worker token for a run made for it, in a workspace of its own in the
// default tenant: a worker token is for a run that exists.
func workerFor(t *testing.T, s *Server) string {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	ws, err := s.Store.SaveWorkspace(ctx, store.Workspace{Name: "tok-ws", Path: dir}, []store.Repo{{Name: "tok", Path: dir + "/tok"}})
	if err != nil {
		t.Fatal(err)
	}
	repos, err := s.Store.Repos(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	return workerIn(t, s, repos[0].ID)
}

// workerIn is workerFor in a lane made for it in the repo.
func workerIn(t *testing.T, s *Server, repo int64) string {
	t.Helper()
	l, err := s.Store.CreateLane(context.Background(), store.Lane{RepoID: repo, Name: "tok-lane", Branch: "tok", Worktree: t.TempDir(), State: store.LaneOpen})
	if err != nil {
		t.Fatal(err)
	}
	return workerOn(t, s, l.ID)
}

// workerOn is workerFor for a run made for it in the lane.
func workerOn(t *testing.T, s *Server, lane int64) string {
	t.Helper()
	run, err := s.Store.CreateRun(context.Background(), store.Run{LaneID: lane, Agent: "claude", State: store.RunRunning})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := s.MintWorker(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// A run's token acts in the tenant of its run's lane, as the user who started the run,
// and a desk token in the tenant of the desk's workspace, as the user who sent the turn:
// what they do lands there, Crook logs it for that user, and naming another tenant is
// refused.
func TestTokensActInTheirTenant(t *testing.T) {
	ctx := context.Background()
	var def, oth tenantWorld
	rig := leakDaemon(t, func(st store.Store) {
		def = seedWorld(t, st.ForTenant(store.DefaultTenantID), "tdef")
		oth = seedWorld(t, st.ForTenant(otherTenant), "toth")
	})
	bob, err := rig.s.users().UserByAlias(ctx, auth.AliasLocal, "bob")
	if err != nil {
		t.Fatal(err)
	}
	rig.mintCallers(t, oth, "bob")
	other := rig.s.Store.ForTenant(otherTenant)
	if p, _ := rig.s.tokens.lookup(rig.tokens["worker"]); p.home != otherTenant || p.actsFor != bob.ID {
		t.Errorf("worker token: home %d for %d, want %d for %d", p.home, p.actsFor, otherTenant, bob.ID)
	}
	if p, _ := rig.s.tokens.lookup(rig.tokens["desk"]); p.home != otherTenant || p.actsFor != bob.ID {
		t.Errorf("desk token: home %d for %d, want %d for %d", p.home, p.actsFor, otherTenant, bob.ID)
	}

	// The worker's own run, and a decision it asks, are in its tenant; the decision's feed
	// item too.
	if code, out := rig.call(t, "worker", http.MethodGet, api.PathRun(rig.workerRun), nil, nil); code != http.StatusOK {
		t.Fatalf("worker reads its run: %d %s", code, out)
	}
	code, out := rig.call(t, "worker", http.MethodPost, api.PathRunDecisions(rig.workerRun), store.Decision{Question: "which way", Options: []string{"a", "b"}}, nil)
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("worker asks a decision: %d %s", code, out)
	}
	ds, _ := other.Decisions(ctx, "")
	found := false
	for _, d := range ds {
		found = found || d.Question == "which way"
	}
	if !found {
		t.Errorf("the worker's decision is not in its tenant: %+v", ds)
	}
	items, _ := rig.s.Store.ForTenant(store.DefaultTenantID).Feed(ctx, 0, 1000)
	for _, it := range items {
		if strings.Contains(it.Text, "which way") {
			t.Errorf("the default tenant's feed tells of the other tenant's decision: %q", it.Text)
		}
	}

	// Another tenant's run is refused, and Crook logs the refusal in the worker's tenant
	// for the user who started the run.
	if code, _ := rig.call(t, "worker", http.MethodGet, api.PathRun(def.run), nil, nil); code != http.StatusForbidden {
		t.Errorf("worker reads another tenant's run: %d, want 403", code)
	}
	vs, err := other.CrookVerdicts(ctx, store.CrookFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	logged := false
	for _, v := range vs {
		if v.Kind == "refuse" && v.User == bob.ID && v.Actor == "worker" {
			logged = true
		}
	}
	if !logged {
		t.Errorf("no refusal logged in the worker's tenant for bob: %+v", vs)
	}

	// The desk reads its own tenant's lanes only.
	code, out = rig.call(t, "desk", http.MethodGet, fmt.Sprintf("%s?workspace_id=%d", api.PathLanes, oth.ws), nil, nil)
	if code != http.StatusOK || !strings.Contains(out, oth.laneName) || strings.Contains(out, def.laneName) {
		t.Errorf("desk lists lanes: %d %.300s", code, out)
	}

	if _, out := rig.call(t, "desk", http.MethodGet, fmt.Sprintf("%s?workspace_id=%d", api.PathLanes, def.ws), nil, nil); strings.Contains(out, def.laneName) {
		t.Errorf("desk lists another tenant's workspace's lanes: %.300s", out)
	}

	// Naming another tenant is refused to both; naming their own is not.
	for _, who := range []string{"worker", "desk"} {
		if code, out := rig.call(t, who, http.MethodGet, api.PathStatus, nil, map[string]string{api.TenantHeader: "default"}); code != http.StatusForbidden || !strings.Contains(out, "tenant other only") {
			t.Errorf("%s naming the default tenant: %d %s, want 403", who, code, out)
		}
		if code, out := rig.call(t, who, http.MethodGet, api.PathStatus, nil, map[string]string{api.TenantHeader: "other"}); code != http.StatusOK {
			t.Errorf("%s naming its own tenant: %d %s", who, code, out)
		}
	}
}

// Spend is recorded in the tenant of the request, or of the run it names: the operator
// naming a tenant records there, and spend on another tenant's run is refused as spend on
// a run that does not exist.
func TestSpendLandsInTheRunsTenant(t *testing.T) {
	ctx := context.Background()
	var def, oth tenantWorld
	rig := leakDaemon(t, func(st store.Store) {
		def = seedWorld(t, st.ForTenant(store.DefaultTenantID), "sdef")
		oth = seedWorld(t, st.ForTenant(otherTenant), "soth")
	})
	day := dispatch.Today()
	spent := func(tenant int64, source string) float64 {
		t.Helper()
		by, err := rig.s.Store.ForTenant(tenant).SpendOn(ctx, day)
		if err != nil {
			t.Fatal(err)
		}
		return by[source].USD
	}
	// The operator naming the other tenant, for its run.
	if code, out := rig.call(t, "operator", http.MethodPost, api.PathSpend, store.Spend{Source: "named", Ref: oth.run, USD: 2}, nil); code != http.StatusOK {
		t.Fatalf("spend in the named tenant: %d %s", code, out)
	}
	if spent(otherTenant, "named") != 2 || spent(store.DefaultTenantID, "named") != 0 {
		t.Errorf("spend for the other tenant's run: other %v, default %v", spent(otherTenant, "named"), spent(store.DefaultTenantID, "named"))
	}
	// The operator in the default tenant, naming the other tenant's run: as if it did not
	// exist, and nothing is recorded.
	code, out := rig.call(t, "operator", http.MethodPost, api.PathSpend, store.Spend{Source: "stray", Ref: oth.run, USD: 3}, map[string]string{api.TenantHeader: "default"})
	ucode, uout := rig.call(t, "operator", http.MethodPost, api.PathSpend, store.Spend{Source: "stray", Ref: 987654, USD: 3}, map[string]string{api.TenantHeader: "default"})
	if code < 400 || code != ucode || strings.ReplaceAll(uout, "987654", fmt.Sprint(oth.run)) != out {
		t.Errorf("spend on another tenant's run: %d %s; on a run that does not exist: %d %s", code, out, ucode, uout)
	}
	if spent(otherTenant, "stray") != 0 || spent(store.DefaultTenantID, "stray") != 0 {
		t.Error("spend on another tenant's run was recorded")
	}
	// The Runner, on its own: a run's cost goes to the run's tenant, and spend naming no
	// run to the tenant of the request it is for (an ask).
	if err := rig.s.Runner.Spend(ctx, store.Spend{Source: "ended", Ref: oth.run, USD: 4}); err != nil {
		t.Fatal(err)
	}
	if err := rig.s.Runner.Spend(dispatch.WithActing(ctx, dispatch.Acting{Tenant: otherTenant}), store.Spend{Source: "session", USD: 5}); err != nil {
		t.Fatal(err)
	}
	if err := rig.s.Runner.Spend(ctx, store.Spend{Source: "ended", Ref: def.run, USD: 6}); err != nil {
		t.Fatal(err)
	}
	if spent(otherTenant, "ended") != 4 || spent(otherTenant, "session") != 5 || spent(store.DefaultTenantID, "ended") != 6 || spent(store.DefaultTenantID, "session") != 0 {
		t.Errorf("Runner spend: other %v and %v, default %v and %v", spent(otherTenant, "ended"), spent(otherTenant, "session"), spent(store.DefaultTenantID, "ended"), spent(store.DefaultTenantID, "session"))
	}
}
