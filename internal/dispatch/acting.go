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

// WithActing is ctx carrying a.
func WithActing(ctx context.Context, a Acting) context.Context {
	return context.WithValue(ctx, actingKey{}, a)
}

// ActingOf is what ctx carries, and whether it carries one.
func ActingOf(ctx context.Context) (Acting, bool) {
	a, ok := ctx.Value(actingKey{}).(Acting)
	return a, ok
}

// ErrOtherTenant is spend that names a run of a tenant other than the one the request
// is in. It wraps store.ErrNotFound: to the request, that run does not exist.
var ErrOtherTenant = fmt.Errorf("%w: the run is not in this tenant", store.ErrNotFound)

// spendStore is where sp is recorded: the tenant of the run it names, else the tenant
// the request in ctx acts in, else the default tenant (the unscoped store). Spend that
// names a run of another tenant than the request's is ErrOtherTenant.
func (r *Runner) spendStore(ctx context.Context, sp store.Spend) (store.Store, error) {
	st := r.Store
	tenant := int64(0)
	if a, ok := ActingOf(ctx); ok {
		tenant = a.Tenant
	}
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
	if tenant > 0 {
		st = st.ForTenant(tenant)
	}
	return st, nil
}

// inRunTenant is ctx acting in the tenant of the run, for work Shepherd does on its own
// about it (a routed request's answer): what it records lands in that tenant. ctx is
// unchanged when the run is not found.
func (r *Runner) inRunTenant(ctx context.Context, run int64) context.Context {
	t, err := r.Store.TenantOf(ctx, "runs", run)
	if err != nil {
		return ctx
	}
	a, _ := ActingOf(ctx)
	a.Tenant = t
	return WithActing(ctx, a)
}
