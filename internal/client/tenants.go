package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ubixsys/ubixshepherd/internal/api"
)

// Tenants lists the tenants the caller is a member of; the operator token sees all (GET
// /v1/tenants).
func (c *Client) Tenants(ctx context.Context) (api.TenantList, error) {
	var out api.TenantList
	return out, c.do(ctx, http.MethodGet, api.PathTenants, nil, &out)
}

// AddTenant makes a tenant (POST /v1/tenants).
func (c *Client) AddTenant(ctx context.Context, req api.TenantAdd) (api.Tenant, error) {
	var out api.Tenant
	return out, c.do(ctx, http.MethodPost, api.PathTenants, req, &out)
}

// RenameTenant changes a tenant's name (POST /v1/tenants/{slug}/rename).
func (c *Client) RenameTenant(ctx context.Context, slug, name string) (api.Tenant, error) {
	var out api.Tenant
	return out, c.do(ctx, http.MethodPost, api.PathTenants+"/"+url.PathEscape(slug)+"/rename", api.TenantRename{Name: name}, &out)
}

// RemoveTenant removes a tenant that holds no work (POST /v1/tenants/{slug}/remove).
func (c *Client) RemoveTenant(ctx context.Context, slug string, force bool) (api.TenantRemoved, error) {
	var out api.TenantRemoved
	return out, c.do(ctx, http.MethodPost, api.PathTenants+"/"+url.PathEscape(slug)+"/remove", api.TenantRemove{Force: force}, &out)
}
