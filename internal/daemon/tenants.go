package daemon

// The deployment's tenants: listed by anyone signed in (each sees the tenants they are a
// member of), and made, renamed and removed by the operator token or an owner of the
// default tenant (routeRules: deployOwner). Who is in a tenant is `shepherd user role`
// (users.go), which takes any tenant's slug.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// tenantAdmin is a user directory that can also make, rename and remove tenants (the
// SQLite store's).
type tenantAdmin interface {
	AddTenant(ctx context.Context, slug, name, owner string, now time.Time) (store.Tenant, error)
	RenameTenant(ctx context.Context, slug, name string) (store.Tenant, error)
	RemoveTenant(ctx context.Context, slug string, force bool) (memberships int, err error)
}

// tenants is the store's tenant directory, or nil with the answer written when the store
// keeps no users and so no tenants but the default.
func (s *Server) tenants(w http.ResponseWriter) tenantAdmin {
	if ta, ok := s.users().(tenantAdmin); ok {
		return ta
	}
	writeError(w, http.StatusNotFound, errors.New("this store keeps one tenant"))
	return nil
}

type tenantValidationError interface {
	TenantValidation()
}

// tenantError writes the answer for a tenant directory error.
func (s *Server) tenantError(w http.ResponseWriter, err error) {
	var validation tenantValidationError
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, auth.ErrNoUser):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, err)
	case errors.As(err, &validation):
		writeError(w, http.StatusBadRequest, err)
	default:
		s.fail(w, err)
	}
}

func apiTenant(t store.Tenant, role auth.Role) api.Tenant {
	return api.Tenant{Slug: t.Slug, Name: t.Name, Created: t.Created.UTC(), Role: string(role)}
}

// tenantList lists the tenants the caller is a member of, with their role in each. The
// operator token, and the owner on loopback before there is any account, see them all.
func (s *Server) tenantList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principalOf(ctx)
	all, err := s.db(ctx).Tenants(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := api.TenantList{Tenants: []api.Tenant{}}
	var members []auth.Membership
	if p.Role == RoleWeb {
		if members, err = s.memberships(ctx, r, p); err != nil {
			writeError(w, http.StatusUnauthorized, err)
			return
		}
	}
	if members == nil {
		for _, t := range all {
			out.Tenants = append(out.Tenants, apiTenant(t, ""))
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	role := map[string]auth.Role{}
	for _, m := range members {
		role[m.Tenant] = m.Role
	}
	for _, t := range all {
		if rl, ok := role[t.Slug]; ok {
			out.Tenants = append(out.Tenants, apiTenant(t, rl))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) tenantAdd(w http.ResponseWriter, r *http.Request) {
	var req api.TenantAdd
	if !decode(w, r, &req) {
		return
	}
	ta := s.tenants(w)
	if ta == nil {
		return
	}
	name := req.Name
	if name == "" {
		name = req.Slug
	}
	t, err := ta.AddTenant(r.Context(), req.Slug, name, req.Owner, time.Now())
	if err != nil {
		s.tenantError(w, err)
		return
	}
	s.Log.Info("tenant added", "tenant", t.Slug, "owner", req.Owner)
	writeJSON(w, http.StatusOK, apiTenant(t, ""))
}

func (s *Server) tenantRename(w http.ResponseWriter, r *http.Request) {
	var req api.TenantRename
	if !decode(w, r, &req) {
		return
	}
	ta := s.tenants(w)
	if ta == nil {
		return
	}
	t, err := ta.RenameTenant(r.Context(), r.PathValue("slug"), req.Name)
	if err != nil {
		s.tenantError(w, err)
		return
	}
	s.Log.Info("tenant renamed", "tenant", t.Slug, "name", t.Name)
	writeJSON(w, http.StatusOK, apiTenant(t, ""))
}

// tenantRemove removes a tenant that holds no work. The default tenant is never removed,
// and one with members only with force, which takes their memberships away.
func (s *Server) tenantRemove(w http.ResponseWriter, r *http.Request) {
	var req api.TenantRemove
	if !decodeOptional(w, r, &req) {
		return
	}
	slug := r.PathValue("slug")
	if slug == api.DefaultTenantSlug {
		writeError(w, http.StatusConflict, errors.New("the default tenant is never removed"))
		return
	}
	ta := s.tenants(w)
	if ta == nil {
		return
	}
	n, err := ta.RemoveTenant(r.Context(), slug, req.Force)
	if err != nil {
		s.tenantError(w, err)
		return
	}
	s.Log.Info("tenant removed", "tenant", slug, "memberships", n)
	writeJSON(w, http.StatusOK, api.TenantRemoved{Removed: true, Memberships: n})
}
