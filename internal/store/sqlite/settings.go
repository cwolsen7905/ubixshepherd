package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

var _ store.SettingsStore = (*DB)(nil)

func (s *DB) TenantSettings(ctx context.Context) (store.TenantSettings, error) {
	var out store.TenantSettings
	var updated string
	err := s.db.QueryRowContext(ctx, `SELECT doc, version, updated, updated_by FROM tenant_settings WHERE tenant_id = ?`,
		s.newRowTenant()).Scan(&out.Doc, &out.Version, &updated, &out.UpdatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return store.TenantSettings{}, nil
	}
	if err != nil {
		return out, fmt.Errorf("tenant settings: %w", err)
	}
	out.Updated = parseTime(updated)
	return out, nil
}

func (s *DB) PutTenantSettings(ctx context.Context, doc string, version int64, by string) (store.TenantSettings, error) {
	tenant, t := s.newRowTenant(), now()
	var res sql.Result
	var err error
	if version == 0 {
		res, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO tenant_settings (tenant_id, doc, version, updated, updated_by)
			VALUES (?, ?, 1, ?, ?)`, tenant, doc, t, by)
	} else {
		res, err = s.db.ExecContext(ctx, `UPDATE tenant_settings SET doc = ?, version = version + 1, updated = ?, updated_by = ?
			WHERE tenant_id = ? AND version = ?`, doc, t, by, tenant, version)
	}
	if err != nil {
		return store.TenantSettings{}, fmt.Errorf("save tenant settings: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.TenantSettings{}, fmt.Errorf("%w: the settings were saved by someone else since version %d was read", store.ErrConflict, version)
	}
	return s.TenantSettings(ctx)
}
