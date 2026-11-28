package dispatch

import (
	"context"
	"errors"
	"fmt"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// Acting is who a request to the Runner acts for: the tenant it is in and the user it is
// for. The daemon puts it on every request's context (WithActing); work Shepherd does on
// its own carries none.
type Acting struct {
	// Tenant is the tenant's id, 0 for none.
	Tenant int64
	// User is the user's id, 0 for Shepherd itself or a client that is no user.
	User int64
}

type actingKey struct{}

// WithActing is ctx carrying a. Its tenant is the store's (store.InTenant), so every
// writer that scopes by the context's tenant (store.Scoped) writes in it.
func WithActing(ctx context.Context, a Acting) context.Context {
	return store.InTenant(context.WithValue(ctx, actingKey{}, a.User), a.Tenant)
}

// ActingOf is what ctx carries, and whether it is a request's (WithActing). The tenant
// is the context's (store.TenantFrom), which work Shepherd does for a row sets too.
func ActingOf(ctx context.Context) (Acting, bool) {
	u, ok := ctx.Value(actingKey{}).(int64)
	return Acting{Tenant: store.TenantFrom(ctx), User: u}, ok
}

// ErrOtherTenant is spend that names a run of a tenant other than the one the request
// is in. It wraps store.ErrNotFound: to the request, that run does not exist.
var ErrOtherTenant = fmt.Errorf("%w: the run is not in this tenant", store.ErrNotFound)

// spendStore is the tenant view sp is recorded in: the tenant of the run it names, else
// the tenant in ctx, else the default tenant. Spend that
// names a run of another tenant than the request's is ErrOtherTenant.
func (r *Runner) spendStore(ctx context.Context, sp store.Spend) (store.Store, error) {
	st := r.Store
	tenant := store.TenantFrom(ctx)
	if sp.Ref != 0 {
		t, err := st.TenantOf(ctx, "runs", sp.Ref)
		switch {
		case errors.Is(err, store.ErrNotFound):
			// A run no tenant has: the store's own check answers it.
		case err != nil:
			return nil, err
		case tenant > 0 && t != tenant:
			return nil, ErrOtherTenant
		default:
			tenant = t
		}
	}
	if tenant <= 0 {
		tenant = store.DefaultTenantID
	}
	return st.ForTenant(tenant), nil
}

// inRunTenant is ctx in the tenant of the run, for work Shepherd does on its own about it
// (a run's end, a routed request's answer): what it records lands in that tenant. ctx is
// unchanged when the run is not found.
func (r *Runner) inRunTenant(ctx context.Context, run int64) context.Context {
	return store.InRowTenant(ctx, r.Store, "runs", run)
}

// inLaneTenant is inRunTenant for a lane.
func (r *Runner) inLaneTenant(ctx context.Context, lane int64) context.Context {
	return store.InRowTenant(ctx, r.Store, "lanes", lane)
}

// db is the Runner's store as the tenant in ctx sees it: the store a new row of a tenant
// table (a feed item, usage, a held start) is written to.
func (r *Runner) db(ctx context.Context) store.Store { return store.Scoped(ctx, r.Store) }
