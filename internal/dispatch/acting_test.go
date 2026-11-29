package dispatch

import (
	"context"
	"errors"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// A run records the user it was started for: the request's (ActingOf), never what the
// start's body claims, and nobody for a start Shepherd makes on its own.
func TestRunsKeepWhoStartedThem(t *testing.T) {
	f := newFixture(t, "quick")
	ctx := context.Background()
	for _, c := range []struct {
		name string
		ctx  context.Context
		body int64
		want int64
	}{
		{"a request's user", WithActing(ctx, Acting{Tenant: store.DefaultTenantID, User: 9}), 0, 9},
		{"a body cannot claim one", WithActing(ctx, Acting{Tenant: store.DefaultTenantID}), 5, 0},
		{"a request's user over the body's", WithActing(ctx, Acting{Tenant: store.DefaultTenantID, User: 9}), 5, 9},
		{"Shepherd's own start", ctx, 0, 0},
		{"a start from no request keeps the user it was asked for (a held start)", ctx, 4, 4},
	} {
		run, err := f.runner.Start(c.ctx, StartRequest{LaneID: f.lane.ID, Agent: "claude", Prompt: "x", StartedBy: c.body})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := f.wait(t, run.ID)
		if got.StartedBy != c.want {
			t.Errorf("%s: started by %d, want %d", c.name, got.StartedBy, c.want)
		}
	}
}

// Spend that names a run of another tenant than the request's is refused, as a run that
// does not exist.
func TestSpendRefusesAnotherTenantsRun(t *testing.T) {
	f := newFixture(t, "quick")
	ctx := context.Background()
	run, err := f.st.CreateRun(ctx, store.Run{LaneID: f.lane.ID, Agent: "claude", State: store.RunSucceeded})
	if err != nil {
		t.Fatal(err)
	}
	err = f.runner.Spend(WithActing(ctx, Acting{Tenant: 2}), store.Spend{Source: "claude", Ref: run.ID, USD: 1})
	if !errors.Is(err, ErrOtherTenant) || !errors.Is(err, store.ErrNotFound) {
		t.Errorf("spend on another tenant's run: %v", err)
	}
	if err := f.runner.Spend(WithActing(ctx, Acting{Tenant: store.DefaultTenantID}), store.Spend{Source: "claude", Ref: run.ID, USD: 1}); err != nil {
		t.Errorf("spend on the tenant's own run: %v", err)
	}
	if spent, _, _ := f.runner.Spent(ctx); spent != 1 {
		t.Errorf("spent %v, want 1", spent)
	}
}
