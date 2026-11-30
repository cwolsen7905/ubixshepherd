package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// A tenant's settings are its own: each view reads and saves only its tenant's row, a save
// over a newer one is refused, and the unscoped store is the default tenant's.
func TestTenantSettings(t *testing.T) {
	ctx := context.Background()
	db, _ := open(t)
	if _, err := db.db.ExecContext(ctx, `INSERT INTO tenants (id, slug, name, created) VALUES (2, 'other', 'Other', '2026-11-27T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	a := db.ForTenant(1).(store.SettingsStore)
	b := db.ForTenant(2).(store.SettingsStore)
	if got, err := a.TenantSettings(ctx); err != nil || got.Version != 0 || got.Doc != "" {
		t.Fatalf("no settings yet = %+v, %v", got, err)
	}
	s1, err := a.PutTenantSettings(ctx, "repos: {}\n", 0, "alice")
	if err != nil || s1.Version != 1 || s1.UpdatedBy != "alice" || s1.Updated.IsZero() {
		t.Fatalf("first save = %+v, %v", s1, err)
	}
	if _, err := a.PutTenantSettings(ctx, "x: 1\n", 0, "alice"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a second first save = %v, want a conflict", err)
	}
	s2, err := a.PutTenantSettings(ctx, "desk: {}\n", 1, "bob")
	if err != nil || s2.Version != 2 || s2.Doc != "desk: {}\n" {
		t.Fatalf("second save = %+v, %v", s2, err)
	}
	if _, err := a.PutTenantSettings(ctx, "y: 1\n", 1, "bob"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a save at an old version = %v, want a conflict", err)
	}
	// The other tenant sees none of it, and its own save is its own.
	if got, _ := b.TenantSettings(ctx); got.Version != 0 {
		t.Fatalf("tenant 2 sees %+v", got)
	}
	if _, err := b.PutTenantSettings(ctx, "secret: 2\n", 2, "eve"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("tenant 2 saving at tenant 1's version = %v, want a conflict", err)
	}
	if _, err := b.PutTenantSettings(ctx, "repos: {}\n", 0, "bob"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.TenantSettings(ctx); got.Doc != "desk: {}\n" || got.Version != 2 {
		t.Fatalf("tenant 1 after tenant 2 saved = %+v", got)
	}
	// The unscoped store is the default tenant's.
	if got, _ := db.TenantSettings(ctx); got.Version != 2 {
		t.Fatalf("unscoped = %+v", got)
	}
}
