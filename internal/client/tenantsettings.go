package client

import (
	"context"
	"net/http"

	"github.com/ubixsys/ubixshepherd/internal/api"
)

// TenantSettings reads the tenant's own settings and where each value came from (GET
// /v1/tenant-settings).
func (c *Client) TenantSettings(ctx context.Context) (api.TenantSettingsDoc, error) {
	var out api.TenantSettingsDoc
	return out, c.do(ctx, http.MethodGet, api.PathTenantSettings, nil, &out)
}

// ImportSettings asks what a config.yaml would write into the tenant's settings, and
// without DryRun writes it (POST /v1/tenant-settings/import).
func (c *Client) ImportSettings(ctx context.Context, in api.SettingsImport) (api.SettingsImported, error) {
	var out api.SettingsImported
	return out, c.do(ctx, http.MethodPost, api.PathTenantSettingsImport, in, &out)
}
