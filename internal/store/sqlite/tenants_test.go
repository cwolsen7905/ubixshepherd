package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

func TestCheckTenantSlug(t *testing.T) {
	for _, ok := range []string{"a", "acme", "team-2", "0", strings.Repeat("a", 32)} {
		if err := CheckTenantSlug(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Acme", "acme!", "-a", "a-", "a b", "a_b", "ä", strings.Repeat("a", 33)} {
		if CheckTenantSlug(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
	if _, err := CleanTenantName("  "); err == nil {
		t.Error("a blank name passed")
	}
	if _, err := CleanTenantName("a\nb"); err == nil {
		t.Error("a name with a newline passed")
	}
	if n, err := CleanTenantName("  Acme Ltd "); err != nil || n != "Acme Ltd" {
		t.Errorf("name = %q, %v", n, err)
	}
}

// A new tenant's id is past every tenant_id a row carries, so it never takes over rows a
// tenant gone before it left behind; a clash and an unknown owner make nothing.
func TestAddTenant(t *testing.T) {
	db, _ := open(t)
	ctx := context.Background()
	dir := db.Users().(userDir)
	now := time.Now()
	a, err := dir.AddTenant(ctx, "acme", "Acme", "", now)
	if err != nil || a.ID != 2 || a.Name != "Acme" {
		t.Fatalf("acme = %+v, %v", a, err)
	}
	if _, err := db.db.ExecContext(ctx, `INSERT INTO feed (kind, text, ref, created, tenant_id) VALUES ('note', 'left', 0, '2026-11-27T00:00:00Z', 7)`); err != nil {
		t.Fatal(err)
	}
	b, err := dir.AddTenant(ctx, "beta", "Beta", "", now)
	if err != nil || b.ID != 8 {
		t.Fatalf("beta = %+v, %v: want id 8, past the feed row's tenant 7", b, err)
	}
	if _, err := dir.AddTenant(ctx, "acme", "Again", "", now); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a slug clash: %v", err)
	}
	if _, err := dir.AddTenant(ctx, "gamma", "Gamma", "nobody", now); !errors.Is(err, auth.ErrNoUser) {
		t.Fatalf("an unknown owner: %v", err)
	}
	ts, _ := db.Tenants(ctx)
	if len(ts) != 3 {
		t.Fatalf("tenants = %+v", ts)
	}
}

// Removal never cascades into work: the default tenant is refused, members need force,
// and a tenant with any other row is refused even with force.
func TestRemoveTenant(t *testing.T) {
	db, _ := open(t)
	ctx := context.Background()
	dir := db.Users().(userDir)
	now := time.Now()
	if _, err := dir.RemoveTenant(ctx, "default", true); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("remove default: %v", err)
	}
	if _, err := dir.AddUser(ctx, "alice", "default", auth.RoleOwner, now); err != nil {
		t.Fatal(err)
	}
	acme, err := dir.AddTenant(ctx, "acme", "Acme", "alice", now)
	if err != nil {
		t.Fatal(err)
	}
	var he *HoldsError
	if _, err := dir.RemoveTenant(ctx, "acme", false); !errors.As(err, &he) || he.Work || he.Holds["memberships"] != 1 || !errors.Is(err, store.ErrConflict) {
		t.Fatalf("remove with a member: %v", err)
	}
	if err := db.ForTenant(acme.ID).SetSetting(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	if _, err := dir.RemoveTenant(ctx, "acme", true); !errors.As(err, &he) || !he.Work || he.Holds["settings"] != 1 {
		t.Fatalf("force remove with a setting: %v", err)
	}
	if _, err := db.db.ExecContext(ctx, `DELETE FROM settings WHERE tenant_id = ?`, acme.ID); err != nil {
		t.Fatal(err)
	}
	n, err := dir.RemoveTenant(ctx, "acme", true)
	if err != nil || n != 1 {
		t.Fatalf("force remove: %d, %v", n, err)
	}
	u, _ := dir.UserByAlias(ctx, auth.AliasLocal, "alice")
	if len(u.Members) != 1 || u.Members[0].Tenant != "default" {
		t.Fatalf("alice's memberships after: %+v", u.Members)
	}
	if _, err := dir.RemoveTenant(ctx, "acme", true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("remove again: %v", err)
	}
}
