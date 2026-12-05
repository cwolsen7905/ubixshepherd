package store

import (
	"context"
	"time"
)

// TenantSettings is one tenant's own settings: the parts of config.yaml (repo profiles,
// projects, models, keep-going and desk settings) the tenant keeps in the store, as a YAML
// document over the file (docs/tenant-settings.md). Version counts its saves, from 1; the
// zero value is a tenant that keeps none.
type TenantSettings struct {
	Doc       string
	Version   int64
	Updated   time.Time
	UpdatedBy string
}

// SettingsStore keeps each tenant's settings. It is a separate interface from Store,
// which other stores need not implement. Both methods act on the tenant of the store's
// view; the unscoped store acts on the default tenant's.
type SettingsStore interface {
	// TenantSettings is the tenant's settings; the zero value when it has none.
	TenantSettings(ctx context.Context) (TenantSettings, error)
	// PutTenantSettings replaces the tenant's settings document, if it is still at
	// version (0 for a tenant with none yet), and returns it at its new version. Another
	// save since is an ErrConflict and changes nothing.
	PutTenantSettings(ctx context.Context, doc string, version int64, by string) (TenantSettings, error)
}
