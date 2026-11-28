package sqlite

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// A usage or spend row of one tenant that names another tenant's run (as background work
// once wrote them, through the unscoped store, into the default tenant) shows nothing of
// that run: its joins are scoped to the reader's tenant too.
func TestJoinsStayInTheTenant(t *testing.T) {
	ctx := context.Background()
	db, _ := open(t)
	if _, err := db.db.ExecContext(ctx, `INSERT INTO tenants (id, slug, name, created) VALUES (2, 'other', 'Other', '2026-11-27T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	b := seedTenant(t, db.ForTenant(2), "hidden")
	// Written through the unscoped store: the default tenant's rows, naming tenant 2's run.
	if err := db.AddUsage(ctx, store.Usage{Day: leakDay, Kind: store.UsageRun, RunID: b.run, Agent: "claude", Model: "m", Requests: 1, CostUSD: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddSpend(ctx, store.Spend{Day: leakDay, Source: "claude", Ref: b.run, USD: 3}); err != nil {
		t.Fatal(err)
	}
	def := db.ForTenant(store.DefaultTenantID)
	stats, err := def.UsageStats(ctx, leakDay, leakDay)
	if err != nil {
		t.Fatal(err)
	}
	roll, err := def.SpendRollup(ctx, leakDay, leakDay)
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]any{"usage": stats, "spend": roll} {
		j := fmt.Sprintf("%+v", v)
		if strings.Contains(j, "hidden") {
			t.Errorf("the default tenant's %s shows tenant 2's lane or repo: %s", name, j)
		}
	}
	if roll.Other.USD != 3 {
		t.Errorf("spend naming another tenant's run is not counted as the tenant's other spend: %+v", roll)
	}
}
