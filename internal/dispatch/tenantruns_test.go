package dispatch

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// A run in another tenant's lane, started and ended with no request behind it (as
// keep-going or a fix starts one), writes everything in that tenant: its feed items, its
// spend, its usage, a budget's warning. The default tenant sees none of it.
func TestRunWritesLandInItsTenant(t *testing.T) {
	f := newFixture(t, "quick")
	ctx := context.Background()
	raw, err := sql.Open("sqlite", f.db)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{
		`INSERT INTO tenants (id, slug, name, created) VALUES (2, 'other', 'Other', '2026-11-27T00:00:00Z')`,
		`UPDATE workspaces SET tenant_id = 2`,
	} {
		if _, err := raw.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := config.Parse([]byte("daemon:\n  budget: 1\n"))
	f.runner.Config = cfg
	t.Setenv("COST", "0.9")
	run, err := f.runner.Start(ctx, StartRequest{LaneID: f.lane.ID, Agent: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, run.ID)
	f.runner.Wait()

	def, other := f.st.ForTenant(store.DefaultTenantID), f.st.ForTenant(2)
	items, _ := def.Feed(ctx, 0, 1000)
	for _, it := range items {
		t.Errorf("the default tenant's feed has %s: %q", it.Kind, it.Text)
	}
	theirs, _ := other.Feed(ctx, 0, 1000)
	var kinds []string
	for _, it := range theirs {
		kinds = append(kinds, it.Kind)
	}
	joined := strings.Join(kinds, ",")
	if !strings.Contains(joined, store.FeedRunStarted) || !strings.Contains(joined, store.FeedBudget) {
		t.Errorf("the run's tenant's feed: %s", joined)
	}
	day := Today()
	if by, _ := def.SpendOn(ctx, day); len(by) != 0 {
		t.Errorf("the default tenant's spend: %+v", by)
	}
	if by, _ := other.SpendOn(ctx, day); by["claude"].USD != 0.9 {
		t.Errorf("the run's tenant's spend: %+v", by)
	}
	if u, _ := def.UsageStats(ctx, day, day); u.Total.Count != 0 {
		t.Errorf("the default tenant's usage: %+v", u.Total)
	}
	if u, _ := other.UsageStats(ctx, day, day); u.Total.Count != 1 {
		t.Errorf("the run's tenant's usage: %+v", u.Total)
	}
}

// The note a run gets while it runs, for trying to skip git hooks, is its lane's
// tenant's too, not only what its end writes.
func TestHookBypassNoteLandsInTheRunsTenant(t *testing.T) {
	f := newFixture(t, "bypass")
	ctx := context.Background()
	raw, err := sql.Open("sqlite", f.db)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{
		`INSERT INTO tenants (id, slug, name, created) VALUES (2, 'other', 'Other', '2026-11-27T00:00:00Z')`,
		`UPDATE workspaces SET tenant_id = 2`,
	} {
		if _, err := raw.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	run, err := f.runner.Start(ctx, StartRequest{LaneID: f.lane.ID, Agent: "claude", Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, run.ID)
	f.runner.Wait()

	items, _ := f.st.ForTenant(store.DefaultTenantID).Feed(ctx, 0, 1000)
	for _, it := range items {
		t.Errorf("the default tenant's feed has %s: %q", it.Kind, it.Text)
	}
	theirs, _ := f.st.ForTenant(2).Feed(ctx, 0, 1000)
	found := false
	for _, it := range theirs {
		if it.Kind == store.FeedGate && strings.Contains(it.Text, "tried to skip git hooks") {
			found = true
		}
	}
	if !found {
		t.Errorf("the run's tenant has no hook-skip note: %+v", theirs)
	}
}
