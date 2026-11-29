package api

import "time"

// PathTenants is the deployment's tenants (docs/hosted.md, "Tenants and roles"):
//
//	GET  /v1/tenants                 the tenants the caller is a member of; the operator sees all
//	POST /v1/tenants                 TenantAdd: make one, answers Tenant
//	POST /v1/tenants/{slug}/rename   TenantRename: change its name, answers Tenant
//	POST /v1/tenants/{slug}/remove   TenantRemove: remove an empty one, answers TenantRemoved
//
// Making, renaming and removing a tenant are the deployment's: the operator token, or an
// owner of the default tenant acting in it.
const PathTenants = "/v1/tenants"

// DefaultTenantSlug is the slug of the tenant every deployment starts with. It can be
// renamed but never removed.
const DefaultTenantSlug = "default"

// Tenant is a tenant as listed.
type Tenant struct {
	Slug    string    `json:"slug"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	// Role is the caller's role in it; empty for the operator token, which has none.
	Role string `json:"role,omitempty"`
}

// TenantList is GET /v1/tenants.
type TenantList struct {
	Tenants []Tenant `json:"tenants"`
}

// TenantAdd is the body of POST /v1/tenants. Name is the slug when empty; Owner, when
// set, is a user (by name) made the new tenant's owner.
type TenantAdd struct {
	Slug  string `json:"slug"`
	Name  string `json:"name,omitempty"`
	Owner string `json:"owner,omitempty"`
}

// TenantRename is the body of POST /v1/tenants/{slug}/rename.
type TenantRename struct {
	Name string `json:"name"`
}

// TenantRemove is the body of POST /v1/tenants/{slug}/remove. Force removes the tenant's
// memberships with it; a tenant that holds any work is refused even so.
type TenantRemove struct {
	Force bool `json:"force,omitempty"`
}

// TenantRemoved is the reply of POST /v1/tenants/{slug}/remove: what went with it.
type TenantRemoved struct {
	Removed     bool `json:"removed"`
	Memberships int  `json:"memberships"`
}
