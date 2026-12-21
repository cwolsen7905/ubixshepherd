package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/version"
)

// Calls down the link (docs/cluster.md, "Reading a worker"). The controller sends a call
// frame naming one request of the worker's own API; the worker checks it against the
// paths it allows for its capabilities, serves it on its own API as the link principal,
// and sends the answer back in a reply frame. Many calls share the link at once, matched
// by id, and each has its own deadline, which both ends keep.

// RoleLinkCall is the principal a worker serves a call from its controller as: the
// system principal in the worker's default tenant, with a viewer's rights, so the role
// rules refuse it every write whatever the allow list says.
const RoleLinkCall = "link-call"

// linkCallPaths are the requests a worker serves over its link, by the capability that
// allows them. Only these are served: a call for anything else is refused by the worker,
// whatever the controller sends. Reads include resolving a path, a lane's diff, a run's
// log, events and diagnoses, and a repo's files (repofiles.go), so the CLI's own commands
// (and the front desk's tools, which run them) work through a worker (--worker);
// actions are the ten a person takes on a lane and its work (clusteract.go).
var linkCallPaths = map[string][]string{
	api.CapRead: {
		"GET " + api.PathWorkspaces,
		"GET " + api.PathRepos,
		"GET " + api.PathRepos + "/{id}" + api.RepoFilesSuffix,
		"GET " + api.PathRepos + "/{id}" + api.RepoFileSuffix,
		"GET " + api.PathRepos + "/{id}" + api.RepoSearchSuffix,
		"GET " + api.PathRepos + "/{id}" + api.RepoCommitsSuffix,
		"GET " + api.PathRepos + "/{id}" + api.RepoLastCommitsSuffix,
		"GET " + api.PathRepos + "/{id}" + api.RepoRefsSuffix,
		"GET " + api.PathResolve,
		"GET " + api.PathLanes,
		"GET " + api.PathLanes + "/{id}/diff",
		"GET " + api.PathRuns,
		"GET " + api.PathRuns + "/{id}",
		"GET " + api.PathRuns + "/{id}/log",
		"GET " + api.PathRuns + "/{id}/events",
		"GET " + api.PathRuns + "/{id}/diagnoses",
		"GET " + api.PathDecisions,
		"GET " + api.PathRequests,
		// Which agent CLIs are signed in on the worker, never a value: for its page.
		"GET " + api.PathAgentSignIns,
	},
	api.CapAct: {
		"POST " + api.PathLanes,
		"POST " + api.PathLanes + "/{id}/close",
		"POST " + api.PathLanes + "/{id}/ship",
		// A lane's scope: widening on the person's answered decision, as lane_widen does,
		// and narrowing its own. Never the operator's free rescope (/scope).
		"POST " + api.PathLanes + "/{id}/widen",
		"POST " + api.PathLanes + "/{id}/narrow",
		"POST " + api.PathRuns,
		"POST " + api.PathRuns + "/{id}/stop",
		"POST " + api.PathDecisions + "/{id}/answer",
		"POST " + api.PathQuestions + "/{id}/answer",
		"POST " + api.PathRequests + "/{id}/close",
	},
}

// linkGrants are the capabilities this worker serves calls for, as its hello names them.
var linkGrants = []string{api.CapRead, api.CapAct}

var (
	// linkCallTimeout is how long the controller waits for a worker's answer.
	linkCallTimeout = 10 * time.Second
	// linkCallMaxWait caps the deadline a worker accepts, whatever a call asks for.
	linkCallMaxWait = time.Minute
	// linkCallsAtOnce is how many calls a worker serves at once on one link; more wait
	// for a turn until their deadline. linkCallsWaiting caps how many may wait: more are
	// answered busy.
	linkCallsAtOnce  = 8
	linkCallsWaiting = 128
	// readCacheSize is how many answers the controller keeps per worker for stale reads,
	// and readCacheBytes how many bytes of answer bodies, whichever is reached first: a
	// caller varying a query cannot make one worker's answers hold more than that.
	readCacheSize  = 200
	readCacheBytes = 8 << 20
)

var (
	allowOnce sync.Once
	allowMux  *http.ServeMux
	// callPathShape is a path a call may name: plain segments under /v1, nothing escaped.
	callPathShape = regexp.MustCompile(`^/v1/[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)
)

// allowedCall is the capability and pattern that allow a request, or "" for one the list
// does not hold. The match is the router's own (a ServeMux of the listed patterns), and
// the method must be the pattern's: a HEAD is not a GET.
func allowedCall(method, p string) (capability, pattern string) {
	allowOnce.Do(func() {
		allowMux = http.NewServeMux()
		for _, pats := range linkCallPaths {
			for _, pat := range pats {
				allowMux.HandleFunc(pat, func(http.ResponseWriter, *http.Request) {})
			}
		}
	})
	u, err := url.Parse(p)
	if err != nil || u.Host != "" || u.Scheme != "" || u.Fragment != "" || !callPathShape.MatchString(u.Path) || path.Clean(u.Path) != u.Path {
		return "", ""
	}
	r, err := http.NewRequest(method, u.Path, nil)
	if err != nil {
		return "", ""
	}
	_, pat := allowMux.Handler(r)
	if pat == "" || !strings.HasPrefix(pat, method+" ") {
		return "", ""
	}
	for c, pats := range linkCallPaths {
		if slices.Contains(pats, pat) && slices.Contains(linkGrants, c) {
			return c, pat
		}
	}
	return "", ""
}

// callReply is a reply frame with the answer's status and a JSON error body.
func callReply(id string, status int, why string) api.LinkFrame {
	b, _ := json.Marshal(api.Error{Error: why})
	return api.LinkFrame{Type: api.FrameReply, CallID: id, Status: status, Body: b}
}

// serveCall answers one call on the worker. ok is false when the call's deadline passed
// before it was answered: the call is abandoned, and nothing is sent back.
func (s *Server) serveCall(ctx context.Context, f api.LinkFrame) (reply api.LinkFrame, ok bool) {
	wait := time.Duration(f.DeadlineMS) * time.Millisecond
	if wait <= 0 {
		return callReply(f.CallID, http.StatusBadRequest, "a call needs a deadline"), true
	}
	wait = min(wait, linkCallMaxWait)
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	switch c, _ := allowedCall(f.Method, f.Path); c {
	case api.CapRead:
		if f.Body != nil {
			return callReply(f.CallID, http.StatusBadRequest, "a read carries no body"), true
		}
	case api.CapAct:
		return s.serveAct(ctx, f)
	default:
		s.Log.Warn("refused a call from the controller", "method", f.Method, "path", f.Path)
		return callReply(f.CallID, http.StatusForbidden, fmt.Sprintf("this worker does not serve %s %s over its link", f.Method, f.Path)), true
	}
	reply, _ = s.serveLocal(ctx, principal{Role: RoleLinkCall}, f)
	if ctx.Err() != nil {
		s.Log.Info("abandoned a call past its deadline", "path", f.Path, "deadline", wait.String())
		return api.LinkFrame{}, false
	}
	return reply, true
}

// serveLocal serves a call's request on this daemon's own API as the principal, with a
// token minted for it alone, and returns the answer as a reply. ran says the request
// reached the API's handler: an answer without it is the link's own, and nothing was done.
func (s *Server) serveLocal(ctx context.Context, p principal, f api.LinkFrame) (reply api.LinkFrame, ran bool) {
	hp := s.apiHandler.Load()
	if hp == nil {
		return callReply(f.CallID, http.StatusServiceUnavailable, "this worker's API is not up yet"), false
	}
	tok, err := s.tokens.mint(p)
	if err != nil {
		return callReply(f.CallID, http.StatusInternalServerError, "could not make the call's token"), false
	}
	defer s.RevokeToken(tok)
	var rd io.Reader
	if f.Body != nil {
		rd = bytes.NewReader(f.Body)
	}
	r, err := http.NewRequestWithContext(ctx, f.Method, "http://127.0.0.1"+f.Path, rd)
	if err != nil {
		return callReply(f.CallID, http.StatusBadRequest, "the call's path is not a request"), false
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set(api.ClientHeader, "shepherd-link/"+version.Version)
	if f.Body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.RemoteAddr = "127.0.0.1:0"
	rec := &callRecorder{h: http.Header{}, code: http.StatusOK}
	(*hp).ServeHTTP(rec, r)
	if rec.over {
		return callReply(f.CallID, http.StatusBadGateway, fmt.Sprintf("the answer is over %d KiB: read less at once", api.MaxReplyBody>>10)), true
	}
	body := rec.body
	if !json.Valid(body) {
		body, _ = json.Marshal(string(body))
		if len(body) > api.MaxReplyBody {
			return callReply(f.CallID, http.StatusBadGateway, fmt.Sprintf("the answer is over %d KiB: read less at once", api.MaxReplyBody>>10)), true
		}
	}
	return api.LinkFrame{Type: api.FrameReply, CallID: f.CallID, Status: rec.code, Body: body}, true
}

// callRecorder keeps a handler's answer in memory, up to the reply's limit.
type callRecorder struct {
	h     http.Header
	code  int
	wrote bool
	body  []byte
	over  bool
}

func (c *callRecorder) Header() http.Header { return c.h }

func (c *callRecorder) WriteHeader(code int) {
	if !c.wrote {
		c.code, c.wrote = code, true
	}
}

func (c *callRecorder) Write(b []byte) (int, error) {
	c.wrote = true
	if len(c.body)+len(b) > api.MaxReplyBody {
		c.over = true
		return len(b), nil
	}
	c.body = append(c.body, b...)
	return len(b), nil
}

// answerCalls returns the worker's handler for the call frames of one link: each call is
// served in its own goroutine, at most linkCallsAtOnce at once, and its reply written when
// it is ready, so a slow call holds up no other. A call that waits for a turn past its
// deadline is abandoned, as one served past it is.
func (s *Server) answerCalls(ctx context.Context, conn *websocket.Conn) func(api.LinkFrame) {
	slots := make(chan struct{}, linkCallsAtOnce)
	waiting := make(chan struct{}, linkCallsWaiting)
	return func(f api.LinkFrame) {
		if f.CallID == "" {
			return
		}
		select {
		case waiting <- struct{}{}:
		default:
			writeFrame(ctx, conn, callReply(f.CallID, http.StatusServiceUnavailable, "this worker is answering too many calls at once: try again"))
			return
		}
		go func() {
			defer func() { <-waiting }()
			turn := time.NewTimer(min(time.Duration(f.DeadlineMS)*time.Millisecond, linkCallMaxWait))
			defer turn.Stop()
			select {
			case slots <- struct{}{}:
			case <-turn.C:
				return
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			if reply, ok := s.serveCall(ctx, f); ok && ctx.Err() == nil {
				writeFrame(ctx, conn, reply)
			}
		}()
	}
}

// The controller's side.

// errOffline is a call to a worker that has no link up.
type errOffline struct {
	name  string
	since time.Time
}

func (e errOffline) Error() string {
	if e.since.IsZero() {
		return e.name + " is offline: it has never linked"
	}
	return fmt.Sprintf("%s is offline since %s", e.name, e.since.UTC().Format(time.RFC3339))
}

// errNoCapability is a call to a worker whose hello did not name the capability.
var errNoCapability = errors.New("the worker does not serve this capability")

// callWorker sends one call down a worker's link and waits for its reply, until the
// deadline, the caller giving up, or the link ending. A worker that is offline, or that
// did not name the capability, is not sent anything.
func (s *Server) callWorker(ctx context.Context, name, capability string, call api.LinkFrame) (api.LinkFrame, error) {
	s.cluster.mu.Lock()
	l := s.cluster.links[name]
	if l == nil {
		s.cluster.mu.Unlock()
		return api.LinkFrame{}, errOffline{name: name}
	}
	if !slices.Contains(l.caps, capability) {
		s.cluster.mu.Unlock()
		return api.LinkFrame{}, errNoCapability
	}
	id := newUUID()
	ch := make(chan api.LinkFrame, 1)
	if l.pending == nil {
		l.pending = map[string]chan api.LinkFrame{}
	}
	l.pending[id] = ch
	conn, done := l.conn, l.done
	s.cluster.mu.Unlock()
	defer func() {
		s.cluster.mu.Lock()
		delete(l.pending, id)
		s.cluster.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, linkCallTimeout)
	defer cancel()
	call.Type, call.CallID, call.DeadlineMS = api.FrameCall, id, linkCallTimeout.Milliseconds()
	if call.Key == "" {
		call.Key = newUUID()
	}
	err := writeFrame(ctx, conn, call)
	if err != nil {
		return api.LinkFrame{}, fmt.Errorf("could not send the call to %s: %w", name, err)
	}
	select {
	case f := <-ch:
		return f, nil
	case <-done:
		return api.LinkFrame{}, fmt.Errorf("the link to %s dropped before it answered", name)
	case <-ctx.Done():
		return api.LinkFrame{}, ctx.Err()
	}
}

// deliver hands a reply to the call waiting for it, under the cluster's lock. A reply no
// call waits for (one past its deadline) is dropped.
func (l *liveLink) deliver(f api.LinkFrame) {
	if ch := l.pending[f.CallID]; ch != nil {
		delete(l.pending, f.CallID)
		ch <- f
	}
}

// readCache is the last answer the controller had to each read of each worker, for
// reads while the worker is offline. It is memory only, per worker, bounded, and keyed by
// the tenant the read was in as well as the read.
type readCache struct {
	mu sync.Mutex
	by map[string]map[string]cachedRead
}

type cachedRead struct {
	status int
	body   json.RawMessage
	at     time.Time
}

func (c *readCache) put(worker, key string, v cachedRead) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.by == nil {
		c.by = map[string]map[string]cachedRead{}
	}
	m := c.by[worker]
	if m == nil {
		m = map[string]cachedRead{}
		c.by[worker] = m
	}
	if len(v.body) > readCacheBytes {
		delete(m, key) // too big to keep: an offline read of it says offline, not stale
		return
	}
	m[key] = v
	size := 0
	for _, e := range m {
		size += len(e.body)
	}
	for len(m) > readCacheSize || size > readCacheBytes {
		oldest, at := "", time.Time{}
		for k, e := range m {
			if k != key && (oldest == "" || e.at.Before(at)) {
				oldest, at = k, e.at
			}
		}
		if oldest == "" {
			break
		}
		size -= len(m[oldest].body)
		delete(m, oldest)
	}
}

func (c *readCache) get(worker, key string) (cachedRead, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.by[worker][key]
	return v, ok
}

// forget drops a worker's answers, when it is revoked or removed.
func (c *readCache) forget(worker string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.by, worker)
}

// workerRead is GET /v1/cluster/workers/{name}/read/{path...}: the worker's own answer
// to GET /v1/{path} with the request's query, read through its link while it is online,
// and the last answer, marked stale with its age, while it is not. A caller reads only
// the workers of the tenant it acts in: another tenant's worker answers as one that does
// not exist.
func (s *Server) workerRead(w http.ResponseWriter, r *http.Request) {
	ms := s.workers(w)
	if ms == nil {
		return
	}
	ctx := r.Context()
	p := principalOf(ctx)
	name := r.PathValue("name")
	list, err := ms.Workers(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	var m *store.Worker
	for i := range list {
		if list[i].Name == name {
			m = &list[i]
		}
	}
	if m == nil || s.workerTenant(ctx, name) != tenantOrDefault(p.tenant) {
		writeError(w, http.StatusNotFound, errors.New("no worker "+name))
		return
	}
	wp := "/v1/" + r.PathValue("path")
	if r.URL.RawQuery != "" {
		wp += "?" + r.URL.RawQuery
	}
	key := fmt.Sprintf("%d %s", tenantOrDefault(p.tenant), wp)
	out := api.WorkerRead{Worker: name}
	f, err := s.callWorker(ctx, name, api.CapRead, api.LinkFrame{Method: http.MethodGet, Path: wp})
	var off errOffline
	switch {
	case errors.As(err, &off):
		off.since = m.LastSeen
		if !m.LastSeen.IsZero() {
			since := m.LastSeen.UTC()
			out.OfflineSince = &since
		}
		c, ok := s.cluster.reads.get(name, key)
		if !ok {
			out.Error = off.Error()
			writeJSON(w, http.StatusServiceUnavailable, out)
			return
		}
		age, at := time.Since(c.at), c.at.UTC()
		out.Status, out.Body, out.AsOf, out.Stale, out.AgeSeconds = c.status, c.body, &at, true, int64(age.Seconds())
		out.Note = fmt.Sprintf("%s; this is its last answer, from %s (%s old)", off.Error(), c.at.UTC().Format(time.RFC3339), age.Round(time.Second))
		writeJSON(w, http.StatusOK, out)
		return
	case errors.Is(err, errNoCapability):
		out.Online, out.Unsupported = true, true
		out.Note = fmt.Sprintf("%s runs %s, which does not serve reads through the link: upgrade it to read its lanes and runs here", name, cmp.Or(m.Version, "an older version"))
		writeJSON(w, http.StatusOK, out)
		return
	case errors.Is(err, context.DeadlineExceeded):
		out.Online, out.Error = true, fmt.Sprintf("%s did not answer within %s", name, linkCallTimeout)
		writeJSON(w, http.StatusGatewayTimeout, out)
		return
	case err != nil:
		out.Error = err.Error()
		writeJSON(w, http.StatusBadGateway, out)
		return
	}
	now := time.Now().UTC()
	out.Online, out.Status, out.Body, out.AsOf = true, f.Status, f.Body, &now
	if f.Status == http.StatusOK {
		s.cluster.reads.put(name, key, cachedRead{status: f.Status, body: f.Body, at: now})
	} else {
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

func tenantOrDefault(t int64) int64 {
	if t <= 0 {
		return store.DefaultTenantID
	}
	return t
}

// linkCallRole is the role the link principal has in the worker's tenant.
const linkCallRole = auth.RoleViewer
