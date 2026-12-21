package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/crook"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/workspace"
)

// Actions through the link (docs/cluster.md, "Acting on a worker"). The controller sends
// an act call with the person who asked; the worker checks it against its act list, does
// it once per idempotency key on its own API as that person (their role, capped at
// member), and answers. The lane, its worktree and its runs stay on the worker.

// RoleLinkAct is the principal a worker takes an action from its controller as: in its
// default tenant, with the asking person's role capped at member, so the controller can
// never ask for more than an agent's work. Its user is the person's name at the
// controller, which Crook records; it acts for no local user (actingUser is 0), so a name
// that happens to match one of the worker's own users borrows nothing of theirs.
const RoleLinkAct = "link-act"

var (
	// actKeyTTL is how long a worker keeps an action's answer under its idempotency key,
	// and actKeysMax how many it keeps at most.
	actKeyTTL  = 10 * time.Minute
	actKeysMax = 2000
	// actLongWait are the actions a worker lets run longer than linkCallMaxWait, by their
	// pattern: shipping a lane runs the repo's gate first (fold.GateTimeout), which must
	// not be cut off partway. The controller still answers after linkCallTimeout, and a
	// retry with the same key gets the answer once the worker has it.
	actLongWait = map[string]time.Duration{
		"POST " + api.PathLanes + "/{id}/ship": fold.GateTimeout + 5*time.Minute,
	}
)

// actWait is how long a worker lets an action's handler run.
func actWait(method, path string) time.Duration {
	_, pat := allowedCall(method, path)
	return max(linkCallMaxWait, actLongWait[pat])
}

// actKeys are the actions a worker has taken by idempotency key, in memory: a repeat
// within actKeyTTL is answered with the first answer and does nothing.
type actKeys struct {
	mu sync.Mutex
	by map[string]*actEntry
}

type actEntry struct {
	// fp is what the action was (method, path, body and person), so a key reused for
	// another action is refused rather than answered with the wrong answer.
	fp    string
	at    time.Time
	done  chan struct{}
	reply api.LinkFrame
	// unknown says the action reached its handler and ran out of time there: it may
	// have acted, so its key keeps that answer and never runs it again.
	unknown bool
}

// drop forgets the entry under key, if it is still e: an action that never ran, so a
// retry with its key runs it.
func (k *actKeys) drop(key string, e *actEntry) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.by[key] == e {
		delete(k.by, key)
	}
}

// live says the entry still answers for its key: its action is still running (a ship can
// run longer than actKeyTTL), or ended less than actKeyTTL ago. Called with k.mu held.
func (e *actEntry) live(now time.Time) bool {
	select {
	case <-e.done:
		return now.Sub(e.at) < actKeyTTL
	default:
		return true
	}
}

// claim returns the entry for key, whether this call is the first with it, and whether
// the claim fit in the key cache. A first call fills the entry's reply and closes done.
func (k *actKeys) claim(key, fp string, now time.Time) (*actEntry, bool, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.by == nil {
		k.by = map[string]*actEntry{}
	}
	if e, ok := k.by[key]; ok && e.live(now) {
		return e, false, true
	}
	for id, e := range k.by {
		if !e.live(now) {
			delete(k.by, id)
		}
	}
	if len(k.by) >= actKeysMax {
		oldest, at := "", now
		for id, e := range k.by {
			select {
			case <-e.done:
			default:
				continue
			}
			if oldest == "" || e.at.Before(at) {
				oldest, at = id, e.at
			}
		}
		if oldest == "" {
			return nil, false, false
		}
		delete(k.by, oldest)
	}
	e := &actEntry{fp: fp, at: now, done: make(chan struct{})}
	k.by[key] = e
	return e, true, true
}

// pin records the first call's answer under its key and wakes any repeat waiting on it,
// and returns the answer to send. An answer of the link's own (ran false) of 500 or above
// is not kept: the key is dropped so a retry runs the action. A handler that ran out of
// time (timedOut) is kept as unknown, with an answer that says so, whatever it wrote.
func (k *actKeys) pin(key string, e *actEntry, r api.LinkFrame, ran, timedOut bool) api.LinkFrame {
	switch {
	case !ran && r.Status >= 500:
		k.drop(key, e)
	case ran && timedOut:
		e.unknown = true
		r = callReply(r.CallID, http.StatusGatewayTimeout, fmt.Sprintf("the action ran out of time on the worker partway through, so whether it took effect is unknown: check before acting again; this key (%s) will not run it again", key))
	}
	e.reply = r
	k.mu.Lock()
	e.at = time.Now() // its answer is kept for actKeyTTL from when it ended
	close(e.done)
	k.mu.Unlock()
	return r
}

// actRole is the role an action is taken with on the worker: the person's role at the
// controller, capped at member. The operator there ("") is a member here. ok is false
// for a role this worker does not know.
func actRole(role string) (auth.Role, bool) {
	switch auth.Role(role) {
	case "", auth.RoleOwner, auth.RoleAdmin, auth.RoleMember:
		return auth.RoleMember, true
	case auth.RoleViewer:
		return auth.RoleViewer, true
	}
	return "", false
}

// serveAct takes one action for the controller, once per idempotency key. An action
// that has started is finished whatever the call's deadline, so it is never left half
// done, and its answer is kept under its key: a retry after a timeout gets it rather than
// doing the action again. What a key keeps (pinAct):
//
//   - an answer the handler completed, whatever its status: the action ran;
//   - for a handler that ran out of its own time (actWait) partway, that its
//     outcome is unknown: it may have acted, so the key never runs it again;
//   - nothing, for a failure of the link's own before the handler ran (the API not up, no
//     token): nothing was done, so a retry with the key runs it.
//
// ok is false when the call's deadline passed first, as for a read.
func (s *Server) serveAct(ctx context.Context, f api.LinkFrame) (api.LinkFrame, bool) {
	if f.Key == "" || len(f.Key) > 200 {
		return callReply(f.CallID, http.StatusBadRequest, "an action needs an idempotency key"), true
	}
	role, ok := actRole(f.Role)
	if !ok {
		return callReply(f.CallID, http.StatusForbidden, fmt.Sprintf("the action names a role this worker does not know (%q)", f.Role)), true
	}
	// The tenant's repo profiles at the controller, capped by this worker's own config,
	// are in force before the action runs (ctrlprofiles.go).
	if err := s.takeProfiles(ctx, f.Profiles); err != nil {
		return callReply(f.CallID, http.StatusConflict, err.Error()), true
	}
	sum := sha256.Sum256(f.Body)
	fp := strings.Join([]string{f.Method, f.Path, hex.EncodeToString(sum[:]), f.User, f.Role, f.Actor}, "\x00")
	e, first, ok := s.cluster.acts.claim(f.Key, fp, time.Now())
	if !ok {
		return callReply(f.CallID, http.StatusServiceUnavailable, "too many recent actions are still running; retry later"), true
	}
	if !first {
		if e.fp != fp {
			return callReply(f.CallID, http.StatusConflict, "that idempotency key was used for another action"), true
		}
		select {
		case <-e.done:
		case <-ctx.Done():
			return api.LinkFrame{}, false
		}
		r := e.reply
		r.CallID = f.CallID
		return r, true
	}
	p := principal{Role: RoleLinkAct, Human: f.Actor == api.ActorPerson, linkUser: f.User, linkRole: role}
	done := make(chan api.LinkFrame, 1)
	go func() {
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), actWait(f.Method, f.Path))
		defer cancel()
		r, ran := s.serveLocal(actx, p, f)
		r = s.cluster.acts.pin(f.Key, e, r, ran, actx.Err() != nil)
		done <- r
	}()
	select {
	case r := <-done:
		s.Log.Info("took an action for the controller", "method", f.Method, "path", f.Path, "user", f.User, "status", r.Status)
		return r, true
	case <-ctx.Done():
		s.Log.Info("an action ran past its deadline; its answer is kept for a retry", "path", f.Path, "user", f.User)
		return api.LinkFrame{}, false
	}
}

// The controller's side.

// tenantWorker is the worker the request names, when it is one of the caller's tenant's;
// another tenant's worker answers as one that does not exist.
func (s *Server) tenantWorker(w http.ResponseWriter, r *http.Request) (*store.Worker, bool) {
	ms := s.workers(w)
	if ms == nil {
		return nil, false
	}
	ctx := r.Context()
	name := r.PathValue("name")
	list, err := ms.Workers(ctx)
	if err != nil {
		s.fail(w, err)
		return nil, false
	}
	for i := range list {
		if list[i].Name == name && s.workerTenant(ctx, name) == tenantOrDefault(principalOf(ctx).tenant) {
			return &list[i], true
		}
	}
	writeError(w, http.StatusNotFound, errors.New("no worker "+name))
	return nil, false
}

// workerActCall is POST /v1/cluster/workers/{name}/act/{path...}: the worker's own POST
// /v1/{path} with the request's body, taken on the worker as the person asking. An
// action on an offline worker is refused at once and never queued. The Idempotency-Key
// header names the action, so a retry is done once; one is made up when it is missing,
// and the answer says which.
func (s *Server) workerActCall(w http.ResponseWriter, r *http.Request) {
	m, ok := s.tenantWorker(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	name := m.Name
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, api.MaxCallBody))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("an action through the link carries at most %d KiB", api.MaxCallBody>>10))
		return
	}
	if len(body) == 0 {
		body = nil
	} else if !json.Valid(body) {
		writeError(w, http.StatusBadRequest, errors.New("an action's body is JSON"))
		return
	}
	key := r.Header.Get(api.IdempotencyHeader)
	if len(key) > 200 {
		writeError(w, http.StatusBadRequest, errors.New("an idempotency key is at most 200 characters"))
		return
	}
	if key == "" {
		key = newUUID()
	}
	w.Header().Set(api.IdempotencyHeader, key)
	p := principalOf(ctx)
	actor := api.ActorDesk
	if p.actor() == crook.ActorPerson {
		actor = api.ActorPerson
	}
	wp := "/v1/" + r.PathValue("path")
	if r.URL.RawQuery != "" {
		wp += "?" + r.URL.RawQuery
	}
	profiles, ok := s.actProfiles(w, ctx, name)
	if !ok {
		return
	}
	item, laneName, again := int64(0), "", false
	if wp == api.PathLanes && body != nil {
		if body, item, laneName, again, ok = s.takeLaneItem(ctx, w, body); !ok {
			return
		}
	}
	out := api.WorkerRead{Worker: name}
	f, err := s.callWorker(ctx, name, api.CapAct, api.LinkFrame{
		Method: http.MethodPost, Path: wp, Body: body, Key: key,
		User: s.userName(ctx, p.actingUser()), Role: string(p.role), Actor: actor,
		Profiles: profiles,
	})
	switch {
	case errors.As(err, new(errOffline)):
		off := errOffline{name: name, since: m.LastSeen}
		if !m.LastSeen.IsZero() {
			since := m.LastSeen.UTC()
			out.OfflineSince = &since
		}
		out.Error = off.Error() + ": the action was not sent, and is not queued"
		writeJSON(w, http.StatusServiceUnavailable, out)
		return
	case errors.Is(err, errNoCapability):
		out.Online, out.Unsupported = true, true
		out.Note = fmt.Sprintf("%s runs %s, which does not take actions through the link: upgrade it, or act on it there", name, firstNonEmpty(m.Version, "an older version"))
		out.Error = out.Note
		writeJSON(w, http.StatusNotImplemented, out)
		return
	case errors.Is(err, context.DeadlineExceeded):
		out.Online = true
		out.Error = fmt.Sprintf("%s did not answer within %s; it may still have done it: send it again with %s: %s to get its answer", name, linkCallTimeout, api.IdempotencyHeader, key)
		writeJSON(w, http.StatusGatewayTimeout, out)
		return
	case err != nil:
		out.Error = err.Error()
		writeJSON(w, http.StatusBadGateway, out)
		return
	}
	now := time.Now().UTC()
	out.Online, out.Status, out.Body, out.AsOf = true, f.Status, f.Body, &now
	if wp == api.PathLanes && f.Status == http.StatusOK {
		s.recordLane(ctx, name, f.Body)
		if item != 0 && !again {
			if note, err := s.linkWorkerItem(ctx, name, item, laneName); err != nil {
				s.Log.Warn("link a next item to a worker's lane", "worker", name, "item", item, "err", err)
			} else {
				out.Body = withNote(f.Body, note)
			}
		}
	}
	if f.Status >= 300 {
		var e api.Error
		if json.Unmarshal(f.Body, &e) == nil {
			out.Error = e.Error
		}
	}
	status := f.Status
	if status < 100 || status > 599 {
		status = http.StatusBadGateway
	}
	writeJSON(w, status, out)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// serving are the online workers of a tenant that report a repo by its origin, by name,
// each with whether it has the agent ("" asks for none), and its own name for the repo.
type serving struct {
	name     string
	owner    int64
	hasAgent bool
	repo     string
	fetched  time.Time
}

func (s *Server) servingWorkers(ctx context.Context, tenant int64, origin, agent string) ([]serving, error) {
	ms := s.workerStore()
	if ms == nil || !s.LiveConfig().Cluster.IsController() || origin == "" {
		return nil, nil
	}
	list, err := ms.Workers(ctx)
	if err != nil {
		return nil, err
	}
	var out []serving
	for _, m := range list {
		if s.workerTenant(ctx, m.Name) != tenantOrDefault(tenant) {
			continue
		}
		s.cluster.mu.Lock()
		l := s.cluster.links[m.Name]
		has, agentOK, local, fetched := false, agent == "", "", time.Time{}
		if l != nil {
			if i := slices.IndexFunc(l.repos, func(r api.LinkRepo) bool { return r.Origin == origin }); i >= 0 {
				has, local, fetched = true, l.repos[i].Name, l.repos[i].Fetched
			}
			agentOK = agentOK || slices.Contains(l.agents, agent)
		}
		s.cluster.mu.Unlock()
		if has {
			out = append(out, serving{name: m.Name, owner: m.Owner, hasAgent: agentOK, repo: local, fetched: fetched})
		}
	}
	return out, nil
}

// originNamed is the origin a repo reference names among the online workers of a tenant:
// ref itself when it is a remote one of them reports, else the one origin whose repo a
// worker names ref or whose last path segment is ref. "" with no error is a ref no
// worker has.
func (s *Server) originNamed(ctx context.Context, tenant int64, ref string) (string, error) {
	norm := workspace.NormalizeRemote(ref)
	ms := s.workerStore()
	if ms == nil || norm == "" {
		return "", nil
	}
	list, err := ms.Workers(ctx)
	if err != nil {
		return "", err
	}
	var named []string
	for _, m := range list {
		if s.workerTenant(ctx, m.Name) != tenantOrDefault(tenant) {
			continue
		}
		s.cluster.mu.Lock()
		var repos []api.LinkRepo
		if l := s.cluster.links[m.Name]; l != nil {
			repos = slices.Clone(l.repos)
		}
		s.cluster.mu.Unlock()
		for _, r := range repos {
			if r.Origin == norm {
				return norm, nil
			}
			if strings.EqualFold(r.Name, ref) || path.Base(r.Origin) == norm {
				named = append(named, r.Origin)
			}
		}
	}
	slices.Sort(named)
	named = slices.Compact(named)
	if len(named) > 1 {
		return "", errNoRoute{http.StatusConflict, fmt.Sprintf("%q names more than one repo on this tenant's workers (%s): give its origin", ref, strings.Join(named, ", "))}
	}
	if len(named) == 1 {
		return named[0], nil
	}
	return "", nil
}

// errNoRoute is a repo no worker can take, with why.
type errNoRoute struct {
	code int
	why  string
}

func (e errNoRoute) Error() string { return e.why }

// routeWorker chooses the worker for an action or read on a repo, by its origin (or its
// name on a worker, originNamed). A lane's work goes to the lane's own worker (pinned, or
// found by the lane's name in the lanes the store records), which must be online and
// have the repo. Anything else (a new lane, a read of a base branch or tag) goes to the
// tenant's primary worker for the repo (Config.PrimaryWorker) while it is online, else
// to the online worker that fetched the repo last, else the caller's own worker, else
// the first by name; each with the repo and the agent.
func (s *Server) routeWorker(ctx context.Context, origin, agent, pinned, lane string) (api.WorkerRoute, error) {
	p := principalOf(ctx)
	norm, err := s.originNamed(ctx, p.tenant, origin)
	if err != nil {
		return api.WorkerRoute{}, err
	}
	if norm == "" {
		norm = workspace.NormalizeRemote(origin)
	}
	if norm == "" {
		return api.WorkerRoute{}, errNoRoute{http.StatusBadRequest, fmt.Sprintf("%q is not a repo's origin", origin)}
	}
	if lane != "" && pinned == "" {
		for _, l := range s.storedLanes(ctx, p.tenant) {
			if l.Name == lane && (l.Origin == norm || l.Origin == "") {
				if pinned != "" && pinned != l.Worker {
					return api.WorkerRoute{}, errNoRoute{http.StatusConflict, fmt.Sprintf("lane %s of %s matches more than one worker (%s and %s); name the worker", lane, norm, pinned, l.Worker)}
				}
				pinned = l.Worker
			}
		}
		if pinned == "" {
			return api.WorkerRoute{}, errNoRoute{http.StatusNotFound, fmt.Sprintf("no worker in this tenant has lane %s of %s", lane, norm)}
		}
	}
	ws, err := s.servingWorkers(ctx, p.tenant, norm, agent)
	if err != nil {
		return api.WorkerRoute{}, err
	}
	if pinned != "" {
		for _, w := range ws {
			if w.name == pinned {
				return api.WorkerRoute{Worker: w.name, Why: "the lane's own worker", Origin: norm, Repo: w.repo}, nil
			}
		}
		return api.WorkerRoute{}, errNoRoute{http.StatusConflict, fmt.Sprintf("the lane's worker %s is not online with %s: a lane stays on the worker that opened it", pinned, norm)}
	}
	var fit []serving
	for _, w := range ws {
		if w.hasAgent {
			fit = append(fit, w)
		}
	}
	if len(fit) == 0 {
		why := "no online worker in this tenant has " + norm
		if agent != "" && len(ws) > 0 {
			why = fmt.Sprintf("no online worker in this tenant has %s and %s", norm, agent)
		}
		return api.WorkerRoute{}, errNoRoute{http.StatusNotFound, why}
	}
	pick, why := chooseWorker(fit, s.cfgFor(ctx), norm, p.actingUser())
	out := api.WorkerRoute{Worker: fit[pick].name, Why: why, Origin: norm, Repo: fit[pick].repo}
	for i, w := range fit {
		if i != pick {
			out.Others = append(out.Others, w.name)
		}
	}
	return out, nil
}

// chooseWorker picks among the workers that fit, none of them a lane's own: the tenant's
// primary worker for the repo, else the one that fetched it last, else the caller's own
// (me), else the first. It is the one place the choice is made.
func chooseWorker(fit []serving, cfg config.Config, origin string, me int64) (int, string) {
	if primary := primaryFor(fit, cfg, origin); primary != "" {
		if i := slices.IndexFunc(fit, func(w serving) bool { return w.name == primary }); i >= 0 {
			return i, "the tenant's primary worker for the repo"
		}
	}
	newest, n := -1, 0
	for i, w := range fit {
		switch {
		case w.fetched.IsZero():
		case newest < 0 || w.fetched.After(fit[newest].fetched):
			newest, n = i, 1
		case w.fetched.Equal(fit[newest].fetched):
			n++
		}
	}
	if newest >= 0 && n == 1 && len(fit) > 1 {
		return newest, "the worker that fetched the repo last, at " + fit[newest].fetched.UTC().Format(time.RFC3339)
	}
	if me != 0 {
		for i, w := range fit {
			if w.owner == me {
				return i, "your own worker"
			}
		}
	}
	return 0, "an online worker in this tenant with the repo"
}

// primaryFor is the tenant's primary worker for the repo at origin, by any name the
// workers holding it give it; "" for none.
func primaryFor(ws []serving, cfg config.Config, origin string) string {
	names := []string{origin, path.Base(origin)}
	for _, w := range ws {
		if w.repo != "" {
			names = append(names, w.repo)
		}
	}
	return cfg.PrimaryWorker(names...)
}

// withCandidates is a read's route: out (routeWorker's choice, never a second rule) with
// the chosen worker's fetch time and every online holder of the repo, the chosen first.
// A worker the caller chose, with no lane, is said to be theirs.
func (s *Server) withCandidates(ctx context.Context, out api.WorkerRoute, chosen, lane string) (api.WorkerRoute, error) {
	ws, err := s.servingWorkers(ctx, principalOf(ctx).tenant, out.Origin, "")
	if err != nil {
		return out, err
	}
	primary := primaryFor(ws, s.cfgFor(ctx), out.Origin)
	slices.SortStableFunc(ws, func(a, b serving) int {
		switch {
		case a.name == out.Worker:
			return -1
		case b.name == out.Worker:
			return 1
		}
		return b.fetched.Compare(a.fetched)
	})
	for _, w := range ws {
		if w.name == out.Worker {
			out.Fetched = w.fetched
		}
		out.Candidates = append(out.Candidates, api.ReadCandidate{Worker: w.name, Repo: w.repo, Fetched: w.fetched, Primary: w.name == primary})
	}
	if chosen != "" && lane == "" {
		out.Why = "the worker you chose"
	}
	return out, nil
}

// clusterRoute is GET /v1/cluster/route?origin=&agent=&worker=&lane=: which worker serves
// the repo for the caller (routeWorker). worker names the lane's own worker, when there
// is a lane (or the one the caller chose); lane names the lane, whose worker the store
// records.
func (s *Server) clusterRoute(w http.ResponseWriter, r *http.Request) {
	if s.workers(w) == nil {
		return
	}
	q := r.URL.Query()
	out, err := s.routeWorker(r.Context(), q.Get("origin"), q.Get("agent"), q.Get("worker"), q.Get("lane"))
	if err == nil && q.Get("for") == "read" {
		out, err = s.withCandidates(r.Context(), out, q.Get("worker"), q.Get("lane"))
	}
	var nr errNoRoute
	switch {
	case errors.As(err, &nr):
		writeError(w, nr.code, nr)
	case err != nil:
		s.fail(w, err)
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

// localStartRefused says why a controller does not start an agent of its own on a lane:
// its repo is served by a worker in the caller's tenant, so the run belongs there: one
// online that reports the repo, or one the store records a lane of the repo on, online or
// not. "" lets it start (a daemon that is no controller, or a repo no worker has).
func (s *Server) localStartRefused(ctx context.Context, laneID int64) string {
	if !s.LiveConfig().Cluster.IsController() || laneID == 0 {
		return ""
	}
	l, err := s.db(ctx).Lane(ctx, laneID)
	if err != nil {
		return ""
	}
	repo, err := s.db(ctx).Repo(ctx, l.RepoID)
	if err != nil {
		return ""
	}
	origin := workspace.NormalizeRemote(repo.Remote)
	if origin == "" {
		return ""
	}
	name := ""
	if ws, err := s.servingWorkers(ctx, principalOf(ctx).tenant, origin, ""); err == nil && len(ws) > 0 {
		name = ws[0].name
	}
	for _, sl := range s.storedLanes(ctx, principalOf(ctx).tenant) {
		if name == "" && sl.Origin == origin {
			name = sl.Worker
		}
	}
	if name == "" {
		return ""
	}
	return fmt.Sprintf("%s is served by worker %s, so its runs start there and not on the controller: shepherd --worker %s lane run ..., or POST %s/%s%sruns", repo.Name, name, name, api.PathClusterWorkers, name, api.WorkerActSuffix)
}

// takeLaneItem takes the next-up item out of a lane open sent to a worker: the item is
// the controller's, and its id means nothing on the worker (or another item there). The
// item is checked here as a local open checks it, and linked once the worker opened the
// lane (linkWorkerItem). It returns the body to send, the item and the lane's name, and
// again for an item already started in that lane (a retry); ok is false when it has
// answered the request.
func (s *Server) takeLaneItem(ctx context.Context, w http.ResponseWriter, body []byte) (out []byte, item int64, lane string, again, ok bool) {
	var req api.OpenLaneBody
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &req) != nil || json.Unmarshal(body, &raw) != nil {
		writeError(w, http.StatusBadRequest, errors.New("a lane open's body is a JSON object"))
		return nil, 0, "", false, false
	}
	item = req.Item
	if item == 0 {
		item = req.ForItem
	}
	if item == 0 {
		return body, 0, "", false, true
	}
	if item < 0 {
		writeError(w, http.StatusBadRequest, errors.New("bad item id"))
		return nil, 0, "", false, false
	}
	it, err := s.db(ctx).NextItem(ctx, item)
	// An item already started in a lane of this name on a worker is this open again (a
	// retry with its key): the worker answers it once.
	wl, has := s.workerLaneOf(ctx, it)
	again = err == nil && has && wl.Name == req.Name && it.Lane == workerLaneLink(req.Name, wl.Worker)
	if !again {
		if err := s.checkLaneItem(ctx, item); err != nil {
			s.nextError(w, err)
			return nil, 0, "", false, false
		}
	}
	delete(raw, "item")
	delete(raw, "for_item")
	out, err = json.Marshal(raw)
	if err != nil {
		s.fail(w, err)
		return nil, 0, "", false, false
	}
	return out, item, req.Name, again, true
}

// withNote adds a note to a lane open's answer, as a local open does for its item.
func withNote(body json.RawMessage, note string) json.RawMessage {
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		return body
	}
	var notes []string
	json.Unmarshal(raw["notes"], &notes)
	b, _ := json.Marshal(append(notes, note))
	raw["notes"] = b
	out, err := json.Marshal(raw)
	if err != nil {
		return body
	}
	return out
}

// recordLane records a lane just opened through a worker as that worker's, so it routes
// there before the worker's next waiting frame names it with its origin.
func (s *Server) recordLane(ctx context.Context, worker string, body json.RawMessage) {
	var l fold.Opened
	ms := s.workerStore()
	if ms == nil || json.Unmarshal(body, &l) != nil || l.ID == 0 {
		return
	}
	if err := ms.AddWorkerLane(ctx, worker, s.workerTenant(ctx, worker), store.WorkerLane{ID: l.ID, Name: l.Name}); err != nil {
		s.Log.Warn("record a lane opened through a worker", "worker", worker, "err", err)
	}
}
