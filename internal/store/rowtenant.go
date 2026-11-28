package store

import "context"

// Work Shepherd does on its own (routing, the forge watcher, muster, a run's end) holds
// the unscoped store, which puts a new row in the default tenant. What it writes about a
// row belongs in that row's tenant: these put it there.

type tenantKey struct{}

// InTenant is ctx carrying a tenant: Scoped gives that tenant's view of a store. 0 or
// less leaves ctx as it is.
func InTenant(ctx context.Context, tenant int64) context.Context {
	if tenant <= 0 {
		return ctx
	}
	return context.WithValue(ctx, tenantKey{}, tenant)
}

// TenantFrom is the tenant ctx carries, 0 for none.
func TenantFrom(ctx context.Context) int64 {
	t, _ := ctx.Value(tenantKey{}).(int64)
	return t
}

// Scoped is st as the tenant in ctx sees it: st itself when ctx carries none or st is
// already a tenant's view.
func Scoped(ctx context.Context, st Store) Store {
	if t := TenantFrom(ctx); t > 0 && st.Tenant() == 0 {
		return st.ForTenant(t)
	}
	return st
}

// InRowTenant is ctx carrying the tenant of the row of table whose key is id, so that what
// is written for it lands there. ctx is unchanged when the row is not found or id is 0.
func InRowTenant(ctx context.Context, st Store, table string, id int64) context.Context {
	if id == 0 {
		return ctx
	}
	t, err := st.TenantOf(ctx, table, id)
	if err != nil {
		return ctx
	}
	return InTenant(ctx, t)
}

// RowStore is st as the tenant of the row of table whose key is id sees it: the store to
// write in about that row. st itself when it is already a tenant's view, or the row is
// not found.
func RowStore(ctx context.Context, st Store, table string, id int64) Store {
	if st.Tenant() != 0 {
		return st
	}
	return Scoped(InRowTenant(ctx, st, table, id), st)
}
