package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// Tenants are made, renamed and removed through the user directory: a tenant and who is
// in it are the deployment's, as users are. Reading them is DB.Tenants (tenancy.go).

// tenantBySlug reads one tenant, or store.ErrNotFound.
func tenantBySlug(ctx context.Context, q querier, slug string) (store.Tenant, error) {
	var t store.Tenant
	var created string
	err := q.QueryRowContext(ctx, `SELECT id, slug, name, created FROM tenants WHERE slug = ?`, slug).Scan(&t.ID, &t.Slug, &t.Name, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Tenant{}, fmt.Errorf("%w: no tenant %s", store.ErrNotFound, slug)
	}
	t.Created = parseTime(created)
	return t, err
}

// rootTables are the tables whose rows carry tenant_id, sorted. Every tenant row is in one
// of them or under one (a child table reaches a root through its parents), so counting
// them counts all a tenant holds.
func rootTables() []string {
	var out []string
	for name, t := range tableTenancy {
		if t.kind == rootTable {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// AddTenant makes a tenant with the slug and name and, when owner names a user, makes
// them its owner, all or nothing. store.ErrConflict when the slug is taken, auth.ErrNoUser
// for an owner who does not exist.
//
// Its id is past every id a tenant has had and every tenant_id a row carries, so a new
// tenant never takes over rows a removed one left behind.
func (d userDir) AddTenant(ctx context.Context, slug, name, owner string, now time.Time) (store.Tenant, error) {
	if err := CheckTenantSlug(slug); err != nil {
		return store.Tenant{}, err
	}
	name, err := CleanTenantName(name)
	if err != nil {
		return store.Tenant{}, err
	}
	tx, err := d.s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Tenant{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tenants WHERE slug = ?`, slug).Scan(&n); err != nil {
		return store.Tenant{}, err
	}
	if n > 0 {
		return store.Tenant{}, fmt.Errorf("%w: there is already a tenant %s", store.ErrConflict, slug)
	}
	next := int64(0)
	for _, tbl := range append([]string{"tenants"}, rootTables()...) {
		col := "tenant_id"
		if tbl == "tenants" {
			col = "id"
		}
		var max sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(`+col+`) FROM `+tbl).Scan(&max); err != nil {
			return store.Tenant{}, err
		}
		if max.Int64 > next {
			next = max.Int64
		}
	}
	next++
	if _, err := tx.ExecContext(ctx, `INSERT INTO tenants (id, slug, name, created) VALUES (?, ?, ?, ?)`, next, slug, name, tstr(now)); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			var n int
			if qerr := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tenants WHERE slug = ?`, slug).Scan(&n); qerr != nil {
				return store.Tenant{}, qerr
			}
			if n > 0 {
				return store.Tenant{}, fmt.Errorf("%w: there is already a tenant %s", store.ErrConflict, slug)
			}
		}
		return store.Tenant{}, err
	}
	if owner != "" {
		var uid int64
		err := tx.QueryRowContext(ctx, `SELECT user_id FROM user_aliases WHERE method = ? AND subject = ?`, auth.AliasLocal, owner).Scan(&uid)
		if errors.Is(err, sql.ErrNoRows) {
			return store.Tenant{}, fmt.Errorf("%w: %s", auth.ErrNoUser, owner)
		}
		if err != nil {
			return store.Tenant{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memberships (user_id, tenant_id, role) VALUES (?, ?, ?)`, uid, next, string(auth.RoleOwner)); err != nil {
			return store.Tenant{}, err
		}
	}
	t, err := tenantBySlug(ctx, tx, slug)
	if err != nil {
		return store.Tenant{}, err
	}
	return t, tx.Commit()
}

// RenameTenant changes a tenant's name; its slug, and so every header and membership
// that names it, stays. store.ErrNotFound when there is no such tenant.
func (d userDir) RenameTenant(ctx context.Context, slug, name string) (store.Tenant, error) {
	name, err := CleanTenantName(name)
	if err != nil {
		return store.Tenant{}, err
	}
	res, err := d.s.db.ExecContext(ctx, `UPDATE tenants SET name = ? WHERE slug = ?`, name, slug)
	if err != nil {
		return store.Tenant{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.Tenant{}, fmt.Errorf("%w: no tenant %s", store.ErrNotFound, slug)
	}
	return tenantBySlug(ctx, d.s.db, slug)
}

// holds counts the rows the tenant holds, by table, leaving out the tables where it holds
// none.
func holds(ctx context.Context, q querier, id int64) (map[string]int, error) {
	out := map[string]int{}
	for _, tbl := range rootTables() {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE tenant_id = ?`, id).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out[tbl] = n
		}
	}
	return out, nil
}

// HoldsError is a removal refused because the tenant still holds rows: Holds counts them by
// table. It matches store.ErrConflict.
type HoldsError struct {
	Slug  string
	Holds map[string]int
	// Work says it holds more than memberships, which force does not remove.
	Work bool
}

func (e *HoldsError) Error() string {
	var parts []string
	for _, tbl := range sortedKeys(e.Holds) {
		parts = append(parts, fmt.Sprintf("%s (%d)", strings.ReplaceAll(tbl, "_", " "), e.Holds[tbl]))
	}
	msg := fmt.Sprintf("tenant %s still holds %s", e.Slug, strings.Join(parts, ", "))
	if e.Work {
		return msg + ": a tenant with work in it is never removed, so remove or move its work first"
	}
	return msg + ": --force removes its memberships with it"
}

func (e *HoldsError) Is(target error) bool { return target == store.ErrConflict }

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RemoveTenant removes a tenant that holds nothing. It never cascades into a tenant's
// work: one that holds any row but its memberships is refused (a *HoldsError) whatever
// force says. Memberships are refused too unless force is set, which removes them with
// the tenant. The default tenant is never removed (store.ErrConflict). It returns how many
// memberships went.
func (d userDir) RemoveTenant(ctx context.Context, slug string, force bool) (int, error) {
	tx, err := d.s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t, err := tenantBySlug(ctx, tx, slug)
	if err != nil {
		return 0, err
	}
	if t.ID == store.DefaultTenantID {
		return 0, fmt.Errorf("%w: the default tenant is never removed", store.ErrConflict)
	}
	h, err := holds(ctx, tx, t.ID)
	if err != nil {
		return 0, err
	}
	members := h["memberships"]
	work := len(h) > 1 || (len(h) == 1 && members == 0)
	if work || (members > 0 && !force) {
		return 0, &HoldsError{Slug: slug, Holds: h, Work: work}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memberships WHERE tenant_id = ?`, t.ID); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tenants WHERE id = ?`, t.ID); err != nil {
		return 0, err
	}
	return members, tx.Commit()
}

// MaxTenantSlug and MaxTenantName are the longest slug and name a tenant may have.
const (
	MaxTenantSlug = 32
	MaxTenantName = 100
)

// TenantValidationError is a bad tenant slug or name from the caller.
type TenantValidationError struct{ Err error }

func (e *TenantValidationError) Error() string     { return e.Err.Error() }
func (e *TenantValidationError) Unwrap() error     { return e.Err }
func (e *TenantValidationError) TenantValidation() {}

func tenantValidationError(msg string) error {
	return &TenantValidationError{Err: errors.New(msg)}
}

// CheckTenantSlug says whether s can be a tenant's slug: 1 to MaxTenantSlug lowercase
// letters, digits and hyphens, starting and ending with a letter or digit, so it reads the
// same in a header, a URL and a log.
func CheckTenantSlug(s string) error {
	if s == "" || len(s) > MaxTenantSlug {
		return tenantValidationError("a tenant slug is 1 to 32 characters")
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return tenantValidationError("a tenant slug is lowercase letters, digits and hyphens")
		}
	}
	if s[0] == '-' || s[len(s)-1] == '-' {
		return tenantValidationError("a tenant slug starts and ends with a letter or digit")
	}
	return nil
}

// CleanTenantName is name trimmed, or an error when it is empty, longer than
// MaxTenantName characters, or holds a control character.
func CleanTenantName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > MaxTenantName {
		return "", tenantValidationError("a tenant name is 1 to 100 characters")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", tenantValidationError("a tenant name holds no control characters")
		}
	}
	return name, nil
}
