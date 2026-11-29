package daemon

// Every request is in one tenant. auth (auth.go) resolves the caller to a principal and
// resolveTenant puts it in a tenant with a role; handlers then read and write the store
// through db(ctx), which is that tenant's view. Background work (the watcher, routing,
// muster, the desk) runs on contexts no request made, and db gives it the unscoped store.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// errNoTenant is a request that names a tenant the caller cannot use: one that does not
// exist, or one they are not a member of. Both read the same, so the answer does not say
// which tenants exist.
var errNoTenant = errors.New("no such tenant, or you are not a member of it")

// db is the store as the request in ctx may see it: its tenant's view. A context no
// request made (background work) gets the unscoped store, or the view of the tenant it
// carries (store.InTenant) when the work is for one tenant's row. Handlers use this and never
// s.Store; TestHandlersUseTheTenantStore keeps it so.
func (s *Server) db(ctx context.Context) store.Store {
	if t := principalOf(ctx).tenant; t > 0 {
		return s.Store.ForTenant(t)
	}
	return store.Scoped(ctx, s.Store)
}

// inTenant is a context whose db is the tenant's view, for work a request handed on to a
// goroutine of the daemon's (the Crook log's writer). 0 leaves ctx as it is.
func inTenant(ctx context.Context, tenant int64) context.Context {
	if tenant <= 0 {
		return ctx
	}
	return context.WithValue(ctx, principalKey{}, principal{tenant: tenant})
}

// scoped serves a handler built over a store (the api package's) with the request's
// tenant view.
func (s *Server) scoped(build func(store.Store) http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { build(s.rdb(r))(w, r) }
}

// rdb is db for a request.
func (s *Server) rdb(r *http.Request) store.Store { return s.db(r.Context()) }

// users is the store's user directory, or nil for a store that keeps none.
func (s *Server) users() auth.Users {
	if ap, ok := s.Store.(interface{ Users() auth.Users }); ok {
		return ap.Users()
	}
	return nil
}

// resolveTenant puts the principal in a tenant, with its role there. The tenant comes
// from api.TenantHeader, by slug:
//
//   - The operator token, and a loopback browser of the owner before there is an owner
//     account, are the system principal: any tenant the header names, else the default.
//   - A worker token acts in the tenant of its run's lane, and a desk token in the tenant
//     of the desk's workspace (the default for one with none); each is refused another.
//   - A browser session or device token is its user's: the one tenant they are a member
//     of, or with several the one the header names (the default tenant, when they are a
//     member of it and the header names none).
//
// The error is the answer's text; status is its code.
func (s *Server) resolveTenant(r *http.Request, p principal) (principal, int, error) {
	ctx := r.Context()
	want := strings.TrimSpace(r.Header.Get(api.TenantHeader))
	tenants, err := s.db(ctx).Tenants(ctx)
	if err != nil {
		return p, http.StatusInternalServerError, errors.New("could not read the tenants")
	}
	bySlug := map[string]store.Tenant{}
	for _, t := range tenants {
		bySlug[t.Slug] = t
	}
	def := store.Tenant{ID: store.DefaultTenantID, Slug: "default"}
	for _, t := range tenants {
		if t.ID == store.DefaultTenantID {
			def = t
		}
	}
	set := func(t store.Tenant, role auth.Role) principal {
		p.tenant, p.tenantSlug, p.role = t.ID, t.Slug, role
		return p
	}
	switch p.Role {
	case RoleWorker, RoleDesk:
		home := def
		if p.home != 0 && p.home != def.ID {
			found := false
			for _, t := range tenants {
				if t.ID == p.home {
					home, found = t, true
				}
			}
			if !found {
				return p, http.StatusForbidden, errNoTenant
			}
		}
		if want != "" && want != home.Slug {
			return p, http.StatusForbidden, fmt.Errorf("a %s token acts in tenant %s only", p.Role, home.Slug)
		}
		role, err := s.tokenRole(ctx, p, home)
		if err != nil {
			return p, http.StatusForbidden, err
		}
		return set(home, role), 0, nil
	case RoleLinkCall:
		// A call from this worker's controller: the system principal in the default
		// tenant, the one a daemon on its own keeps its repos in, with a viewer's rights.
		if want != "" && want != def.Slug {
			return p, http.StatusForbidden, errNoTenant
		}
		return set(def, linkCallRole), 0, nil
	case RoleLinkAct:
		// An action from this worker's controller: in the default tenant, with the asking
		// person's role there capped at member (actRole).
		if want != "" && want != def.Slug {
			return p, http.StatusForbidden, errNoTenant
		}
		return set(def, p.linkRole), 0, nil
	case RoleWeb:
	default:
		// The operator, on loopback: the system principal.
		if want == "" {
			return set(def, ""), 0, nil
		}
		t, ok := bySlug[want]
		if !ok {
			return p, http.StatusNotFound, errNoTenant
		}
		return set(t, ""), 0, nil
	}
	members, err := s.memberships(ctx, r, p)
	if err != nil {
		return p, http.StatusUnauthorized, err
	}
	if members == nil {
		// The owner's loopback session before any account was set: the person on
		// their own machine, as the operator token is.
		if want == "" {
			return set(def, ""), 0, nil
		}
		t, ok := bySlug[want]
		if !ok {
			return p, http.StatusNotFound, errNoTenant
		}
		return set(t, ""), 0, nil
	}
	pick := want
	if pick == "" {
		switch {
		case len(members) == 1:
			pick = members[0].Tenant
		case len(members) > 1:
			for _, m := range members {
				if m.Tenant == def.Slug {
					pick = def.Slug
				}
			}
			if pick == "" && r.Method == http.MethodGet && r.URL.Path == api.PathTenants {
				// The tenant list answers from the caller's memberships, whichever tenant
				// they act in, and it is how they learn which one to name.
				pick = members[0].Tenant
			}
			if pick == "" {
				return p, http.StatusBadRequest, fmt.Errorf("you are a member of several tenants: name one with the %s header (shepherd --tenant)", api.TenantHeader)
			}
		}
	}
	for _, m := range members {
		if t, ok := bySlug[m.Tenant]; ok && m.Tenant == pick {
			return set(t, m.Role), 0, nil
		}
	}
	return p, http.StatusForbidden, errNoTenant
}

// tokenRole is the role a worker or desk token has in its tenant, the ceiling the role
// rules hold it to:
//
//   - one acting for a user has that user's role there now (a token for a user no longer a
//     member of the tenant is refused), so a run or desk turn a member started cannot do
//     what only an admin may;
//   - a desk turn the operator sent has none, as the operator token has none;
//   - anything else (a run Shepherd or the operator started, a turn Shepherd started) is a
//     member: it may do an agent's work, and nothing an admin decides.
func (s *Server) tokenRole(ctx context.Context, p principal, home store.Tenant) (auth.Role, error) {
	if p.actsFor == 0 {
		if p.Role == RoleDesk && p.Human {
			return "", nil
		}
		return auth.RoleMember, nil
	}
	dir := s.users()
	if dir == nil {
		return auth.RoleMember, nil
	}
	u, err := dir.User(ctx, p.actsFor)
	switch {
	case errors.Is(err, auth.ErrNoUser) && p.actsFor == auth.OwnerID:
		// The owner on loopback before there is any account: as the operator.
		if p.Role == RoleDesk && p.Human {
			return "", nil
		}
		return auth.RoleMember, nil
	case err != nil:
		return "", fmt.Errorf("this %s token's user is gone", p.Role)
	}
	for _, m := range u.Members {
		if m.Tenant == home.Slug {
			return m.Role, nil
		}
	}
	return "", errNoTenant
}

// memberships are the tenants a browser session's or device token's user belongs to.
// nil, with no error, is the owner on loopback before there is any account: a store with
// no users, or no row for the owner yet.
func (s *Server) memberships(ctx context.Context, r *http.Request, p principal) ([]auth.Membership, error) {
	id := p.userID()
	dir := s.users()
	if dir == nil {
		if isPublic(r) {
			return nil, errors.New("this store keeps no users")
		}
		return nil, nil
	}
	u, err := dir.User(ctx, id)
	switch {
	case errors.Is(err, auth.ErrNoUser) && !isPublic(r) && id == auth.OwnerID:
		return nil, nil
	case err != nil:
		return nil, errors.New("not signed in: your user is gone")
	}
	if len(u.Members) == 0 {
		return nil, errors.New("you are not a member of any tenant")
	}
	return u.Members, nil
}

// Role rules. A user's role in the tenant sets what they may do there; the system
// principal (operator, desk, worker) is not held to one, as its access bits already are.
var roleRank = map[auth.Role]int{auth.RoleViewer: 1, auth.RoleMember: 2, auth.RoleAdmin: 3, auth.RoleOwner: 4}

// atLeast says whether role is min or above it.
func atLeast(role, min auth.Role) bool { return roleRank[role] >= roleRank[min] }

// routeRule is what a route asks of a user: their least role in the tenant, and whether
// the route is the deployment's rather than a tenant's (the daemon's config, its binary,
// its cluster, its one front desk), so only the default tenant may call it for now.
type routeRule struct {
	min        auth.Role
	deployment bool
}

// ruleFor is the route's rule. A route missing from routeRules panics at registration, so
// a new route cannot be served unclassified.
func ruleFor(pattern string) routeRule {
	rule, ok := routeRules[pattern]
	if !ok {
		panic("route " + pattern + " has no entry in routeRules (tenant_roles.go)")
	}
	return rule
}

// roleVerdict says why the caller may not call a route under rule, or "" when they may.
func roleVerdict(p principal, rule routeRule) string {
	if rule.deployment && p.tenant != 0 && p.tenant != store.DefaultTenantID {
		return "this route is the deployment's: only the default tenant may use it"
	}
	if p.role == "" {
		return ""
	}
	if !atLeast(p.role, rule.min) {
		return fmt.Sprintf("your role in tenant %s is %s: this needs %s or above", p.tenantSlug, p.role, rule.min)
	}
	return ""
}

// ownedPaths are the path parameters that name a tenant's row, and how to find it in the
// tenant's view. owned answers a request naming another tenant's row 404, as if it did
// not exist, before the handler runs: handlers that hand an id to the Fold or the Runner
// (which keep the unscoped store) are safe by it.
var ownedPaths = []struct {
	prefix string
	find   func(ctx context.Context, st store.Store, id int64) error
}{
	{api.PathLanes + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.Lane(ctx, id); return err }},
	{api.PathRuns + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.Run(ctx, id); return err }},
	{api.PathRepos + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.Repo(ctx, id); return err }},
	{api.PathWorkspaces + "/{id}", findWorkspace},
	{api.PathDecisions + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.Decision(ctx, id); return err }},
	{api.PathRequests + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.Request(ctx, id); return err }},
	{api.PathArtifacts + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.Artifact(ctx, id); return err }},
	{api.PathNext + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.NextItem(ctx, id); return err }},
	{api.PathTopics + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.Topic(ctx, id); return err }},
	{api.PathQuestions + "/{id}", func(ctx context.Context, st store.Store, id int64) error { _, err := st.Question(ctx, id); return err }},
}

// owned wraps every route so that another tenant's row, named by id in the path's {id},
// the query or a JSON body, is answered exactly as an id no row has: the id is swapped
// for a sentinel no row has before h runs, and the sentinel swapped back in h's answer.
// The handler, and the Fold and the Runner it hands the id to (which keep the unscoped
// store), never see the other tenant's row, and the answer says nothing of whether it
// exists. An id no tenant has, or one that is not a number, is left as it is.
func (s *Server) owned(pattern string, h http.HandlerFunc) http.HandlerFunc {
	_, path, _ := strings.Cut(pattern, " ")
	var pathFind func(context.Context, store.Store, int64) error
	for _, o := range ownedPaths {
		if path == o.prefix || strings.HasPrefix(path, o.prefix+"/") {
			pathFind = o.find
		}
	}
	body := ownedBody[pattern]
	if foreignIDs[pattern] {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if principalOf(r.Context()).tenant <= 0 {
			h(w, r)
			return
		}
		sw := &swaps{}
		if pathFind != nil {
			if id, err := strconv.ParseInt(r.PathValue("id"), 10, 64); err == nil && s.elsewhere(r, pathFind, id) {
				r.SetPathValue("id", sw.add(id))
			}
		}
		if r.URL.RawQuery != "" {
			q := r.URL.Query()
			changed := false
			for field, what := range ownedFields {
				if id, err := strconv.ParseInt(q.Get(field), 10, 64); err == nil && s.elsewhere(r, refFinders[what], id) {
					q.Set(field, sw.add(id))
					changed = true
				}
			}
			if changed {
				r.URL.RawQuery = q.Encode()
			}
		}
		if ct := r.Header.Get("Content-Type"); r.Body != nil && r.Body != http.NoBody && r.Method != http.MethodGet && (ct == "" || strings.Contains(ct, "json")) {
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			if err != nil {
				writeError(w, http.StatusBadRequest, err)
				return
			}
			b = s.swapBody(r, b, body, sw)
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.ContentLength = int64(len(b))
		}
		if len(sw.ids) == 0 {
			h(w, r)
			return
		}
		rec := &swapWriter{ResponseWriter: w, sw: sw, code: http.StatusOK}
		h(rec, r)
		rec.flush()
	}
}

// foreignIDs are routes whose ids are another daemon's: a read through a worker's link
// names the worker's rows, which this store's tenants say nothing of. The route keeps the
// caller to its own tenant's workers itself (workerRead).
var foreignIDs = map[string]bool{
	"GET " + api.PathClusterWorkers + "/{name}" + api.WorkerReadSuffix + "{path...}": true,
	"POST " + api.PathClusterWorkers + "/{name}" + api.WorkerActSuffix + "{path...}": true,
}

// ownedFields are the query and body fields that name a tenant's row by id, and what
// they name; ownedBody adds a route's own.
var ownedFields = map[string]string{
	"workspace_id": "workspace", "repo_id": "repo", "lane_id": "lane", "run_id": "run",
	"continue": "run", "item": "next-up item", "item_id": "next-up item", "for_item": "next-up item",
	"topic_id": "topic", "decision": "decision", "request": "request",
}

// ownedBody are routes whose body names a row in a field of a name ownedFields does not
// give that meaning.
var ownedBody = map[string]map[string]string{
	"POST " + api.PathSpend: {"ref": "run"},
}

// swapBody swaps another tenant's ids in a JSON object body for sentinels.
func (s *Server) swapBody(r *http.Request, b []byte, extra map[string]string, sw *swaps) []byte {
	var body map[string]json.RawMessage
	if json.Unmarshal(b, &body) != nil {
		return b
	}
	changed := false
	check := func(field, what string) {
		raw, ok := body[field]
		var id int64
		if !ok || json.Unmarshal(raw, &id) != nil || !s.elsewhere(r, refFinders[what], id) {
			return
		}
		body[field] = json.RawMessage(sw.add(id))
		changed = true
	}
	for f, what := range ownedFields {
		check(f, what)
	}
	for f, what := range extra {
		check(f, what)
	}
	if !changed {
		return b
	}
	out, err := json.Marshal(body)
	if err != nil {
		return b
	}
	return out
}

// sentinelBase is where the sentinel ids start: far past any id a row gets.
const sentinelBase int64 = 9_100_000_000_000_000_000

// swaps are the ids one request had swapped for sentinels, in order.
type swaps struct{ ids []int64 }

// add is the sentinel for id, as text.
func (sw *swaps) add(id int64) string {
	for i, x := range sw.ids {
		if x == id {
			return strconv.FormatInt(sentinelBase+int64(i), 10)
		}
	}
	sw.ids = append(sw.ids, id)
	return strconv.FormatInt(sentinelBase+int64(len(sw.ids)-1), 10)
}

// back is text with each sentinel put back to the id it stood for.
func (sw *swaps) back(text []byte) []byte {
	for i := len(sw.ids) - 1; i >= 0; i-- {
		text = bytes.ReplaceAll(text, []byte(strconv.FormatInt(sentinelBase+int64(i), 10)), []byte(strconv.FormatInt(sw.ids[i], 10)))
	}
	return text
}

// swapWriter holds an answer until the handler is done, so its sentinels can be swapped
// back before it is sent. A handler that flushes (a stream) switches it to passing each
// write through, swapped as it goes, so a stream answers at once, as it does for an id
// no row has.
type swapWriter struct {
	http.ResponseWriter
	sw        *swaps
	code      int
	buf       bytes.Buffer
	streaming bool
}

func (w *swapWriter) WriteHeader(code int) {
	w.code = code
	if w.streaming {
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *swapWriter) Write(b []byte) (int, error) {
	if w.streaming {
		if _, err := w.ResponseWriter.Write(w.sw.back(b)); err != nil {
			return 0, err
		}
		return len(b), nil
	}
	return w.buf.Write(b)
}

// Flush sends what is held and from then on passes writes through.
func (w *swapWriter) Flush() {
	if !w.streaming {
		w.streaming = true
		w.ResponseWriter.Header().Del("Content-Length")
		w.ResponseWriter.WriteHeader(w.code)
		w.ResponseWriter.Write(w.sw.back(w.buf.Bytes()))
		w.buf.Reset()
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the connection (write deadlines).
func (w *swapWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *swapWriter) flush() {
	if w.streaming {
		return
	}
	w.ResponseWriter.Header().Del("Content-Length")
	w.ResponseWriter.WriteHeader(w.code)
	w.ResponseWriter.Write(w.sw.back(w.buf.Bytes()))
}

// noun is what a path's {id} names, for the 404's words: "lane" for /v1/lanes/{id}.
func noun(prefix string) string {
	p := strings.TrimSuffix(prefix, "/{id}")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		p = p[i+1:]
	}
	return strings.TrimSuffix(p, "s")
}

// ref is a row a request's body or query names by id, for ours.
type ref struct {
	what string
	id   int64
}

func repoRef(id int64) ref { return ref{"repo", id} }
func laneRef(id int64) ref { return ref{"lane", id} }
func runRef(id int64) ref  { return ref{"run", id} }
func itemRef(id int64) ref { return ref{"next-up item", id} }
func wsRef(id int64) ref   { return ref{"workspace", id} }

// refFinders find a row of each kind ownedFields names in a store: nil, or ErrNotFound.
var refFinders = map[string]func(context.Context, store.Store, int64) error{
	"workspace":    findWorkspace,
	"repo":         func(ctx context.Context, st store.Store, id int64) error { _, err := st.Repo(ctx, id); return err },
	"lane":         func(ctx context.Context, st store.Store, id int64) error { _, err := st.Lane(ctx, id); return err },
	"run":          func(ctx context.Context, st store.Store, id int64) error { _, err := st.Run(ctx, id); return err },
	"next-up item": func(ctx context.Context, st store.Store, id int64) error { _, err := st.NextItem(ctx, id); return err },
	"topic":        func(ctx context.Context, st store.Store, id int64) error { _, err := st.Topic(ctx, id); return err },
	"decision":     func(ctx context.Context, st store.Store, id int64) error { _, err := st.Decision(ctx, id); return err },
	"request":      func(ctx context.Context, st store.Store, id int64) error { _, err := st.Request(ctx, id); return err },
}

// ours says whether no row the request names is another tenant's, answering 404 when one
// is. owned has already swapped another tenant's ids in the query and the body for ids no
// row has, so this is a second line: a handler calls it before it hands an id from its
// body to the Fold or the Runner, which keep the unscoped store; an id of 0 names nothing
// and passes.
func (s *Server) ours(w http.ResponseWriter, r *http.Request, refs ...ref) bool {
	for _, x := range refs {
		if x.id == 0 {
			continue
		}
		if s.elsewhere(r, refFinders[x.what], x.id) {
			writeError(w, http.StatusNotFound, fmt.Errorf("no %s %d", x.what, x.id))
			return false
		}
	}
	return true
}

// findWorkspace finds a workspace in st: nil, or ErrNotFound.
func findWorkspace(ctx context.Context, st store.Store, id int64) error {
	wss, err := st.Workspaces(ctx)
	if err != nil {
		return err
	}
	for _, ws := range wss {
		if ws.ID == id {
			return nil
		}
	}
	return store.ErrNotFound
}

// elsewhere says whether the row is another tenant's: missing from the request's view but
// in the store. A request outside any tenant (none is resolved) sees every row.
func (s *Server) elsewhere(r *http.Request, find func(context.Context, store.Store, int64) error, id int64) bool {
	ctx := r.Context()
	if principalOf(ctx).tenant <= 0 {
		return false
	}
	if find(ctx, s.rdb(r), id) == nil {
		return false
	}
	return find(ctx, s.Store, id) == nil
}
