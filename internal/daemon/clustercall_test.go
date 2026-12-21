package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/store/sqlite"
)

// linked is a controller and one worker, enrolled as "work" and linked, with reads.
func linked(t *testing.T, h *controllerRig, m *node) (stop func()) {
	t.Helper()
	if got := m.join(h.addWorker("work")); got != 200 {
		t.Fatalf("join: %d", got)
	}
	stop = m.s.StartCluster(context.Background())
	t.Cleanup(stop)
	eventually(t, "the worker online with reads", func() bool {
		mb, _ := workerOf(h.cluster(), "work")
		return mb.Online && slices.Contains(mb.Capabilities, api.CapRead)
	})
	return stop
}

// readClient gives up on a read the controller never answers, so a test of deadlines
// fails rather than hangs.
var readClient = &http.Client{Timeout: 5 * time.Second}

// read is a read through the controller, as the operator in the tenant named ("" for
// the default), and the raw answer.
func (n *node) read(tenant, worker, path string) (int, api.WorkerRead, string) {
	n.t.Helper()
	req, _ := http.NewRequest("GET", n.loop.URL+api.PathClusterWorkers+"/"+worker+api.WorkerReadSuffix+strings.TrimPrefix(path, "/v1/"), nil)
	req.Header.Set("Authorization", "Bearer "+n.s.Token)
	if tenant != "" {
		req.Header.Set(api.TenantHeader, tenant)
	}
	resp, err := readClient.Do(req)
	if err != nil {
		n.t.Error(err)
		return 0, api.WorkerRead{}, err.Error()
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out api.WorkerRead
	json.Unmarshal(raw, &out)
	return resp.StatusCode, out, string(raw)
}

// own is the worker's own answer to a read, as the operator on its loopback API.
func (n *node) own(path string) (int, any) {
	n.t.Helper()
	req, _ := http.NewRequest("GET", n.loop.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+n.s.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	var v any
	json.NewDecoder(resp.Body).Decode(&v)
	return resp.StatusCode, v
}

func decoded(t *testing.T, b json.RawMessage) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("body %s: %v", b, err)
	}
	return v
}

// seedWork gives a worker a repo with a lane, two runs, a decision and a request.
func seedWork(t *testing.T, m *node) (ws, repo, lane int64, runs []int64) {
	t.Helper()
	ctx := context.Background()
	m.saveRepos("work", store.Repo{Name: "app", Remote: "git@gitlab.example.com:g/app.git"})
	wss, _ := m.st.Workspaces(ctx)
	rs, _ := m.st.Repos(ctx, wss[0].ID)
	l, err := m.st.CreateLane(ctx, store.Lane{RepoID: rs[0].ID, Name: "feat-x", Branch: "feat/x", Worktree: m.home + "/wt", State: store.LaneOpen, Scope: []string{"a/**"}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		run, err := m.st.CreateRun(ctx, store.Run{LaneID: l.ID, Agent: "claude", State: store.RunFailed, Prompt: fmt.Sprintf("task %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run.ID)
	}
	if _, err := m.st.CreateDecision(ctx, store.Decision{RunID: runs[0], Question: "which one", Options: []string{"x", "y"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.st.CreateRequest(ctx, store.Request{FromRun: runs[1], Kind: "question", Lane: "feat-x", Message: "ask", State: store.RequestPending}); err != nil {
		t.Fatal(err)
	}
	return wss[0].ID, rs[0].ID, l.ID, runs
}

// The controller's lane, run, decision and request views of a worker's repo are the
// worker's own, and many reads share the link at once.
func TestReadsThroughTheLinkMatchTheWorker(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	m := h.worker(t, "")
	ws, repo, lane, runs := seedWork(t, m)
	// The controller holds rows of its own, in another tenant, with the same ids as the
	// worker's: the ids in a read are the worker's, and pass through untouched.
	raw, err := sql.Open("sqlite", filepath.Join(h.home, "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO tenants (id, slug, name, created) VALUES (?, 'other', 'Other', '2026-11-27T00:00:00Z')`, otherTenant); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	cws, err := h.st.ForTenant(otherTenant).SaveWorkspace(context.Background(), store.Workspace{Name: "theirs", Path: h.home + "/theirs"}, []store.Repo{{Name: "lib", Path: h.home + "/theirs/lib"}})
	if err != nil || cws.ID != ws {
		t.Fatalf("the controller's own workspace: %+v %v (the worker's is %d)", cws, err, ws)
	}
	linked(t, h, m)

	paths := []string{
		api.PathWorkspaces,
		fmt.Sprintf("%s?workspace_id=%d", api.PathRepos, ws),
		fmt.Sprintf("%s?workspace_id=%d&repo_id=%d", api.PathLanes, ws, repo),
		fmt.Sprintf("%s?lane_id=%d", api.PathRuns, lane),
		fmt.Sprintf("%s/%d", api.PathRuns, runs[0]),
		fmt.Sprintf("%s/%d", api.PathRuns, runs[1]),
		api.PathDecisions,
		api.PathRequests,
	}
	for _, p := range paths {
		code, got, raw := h.read("", "work", p)
		wantCode, want := m.own(p)
		if code != 200 || wantCode != 200 || !got.Online || got.Stale || got.Status != 200 {
			t.Fatalf("%s: %d (worker %d): %s", p, code, wantCode, raw)
		}
		if body := decoded(t, got.Body); !reflect.DeepEqual(body, want) {
			t.Fatalf("%s through the link:\n %v\nthe worker's own:\n %v", p, body, want)
		}
	}
	// The agents' sign-ins are read as the link principal: what is kept for the worker's
	// tenant, by kind, never a value.
	if code, got, raw := h.read("", "work", api.PathAgentSignIns); code != 200 || !strings.Contains(string(got.Body), `"agent":"claude"`) {
		t.Fatalf("sign-ins through the link: %d %s", code, raw)
	}
	// The lanes read names the worker's repo and lane, so the match is not two empty lists.
	_, got, _ := h.read("", "work", paths[2])
	if !strings.Contains(string(got.Body), `"feat-x"`) {
		t.Fatalf("lanes: %s", got.Body)
	}

	// Many reads at once over the one link, each answered with its own.
	var wg sync.WaitGroup
	errs := make(chan string, 32)
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := runs[i%2]
			code, got, raw := h.read("", "work", fmt.Sprintf("%s/%d", api.PathRuns, id))
			var v struct {
				ID int64 `json:"id"`
			}
			json.Unmarshal(got.Body, &v)
			if code != 200 || v.ID != id {
				errs <- fmt.Sprintf("run %d: %d %s", id, code, raw)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

// While the worker is offline, a read it answered before is the last answer, marked
// stale with its age; one it never answered is "offline since", at once.
func TestReadOfAnOfflineWorkerIsStale(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	m := h.worker(t, "")
	_, _, lane, _ := seedWork(t, m)
	stop := linked(t, h, m)
	p := fmt.Sprintf("%s?lane_id=%d", api.PathRuns, lane)
	_, online, _ := h.read("", "work", p)
	if online.Status != 200 {
		t.Fatalf("online read: %+v", online)
	}
	stop()
	eventually(t, "offline", func() bool { mb, _ := workerOf(h.cluster(), "work"); return !mb.Online })
	mb, _ := workerOf(h.cluster(), "work")

	start := time.Now()
	code, got, raw := h.read("", "work", p)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("a stale read took %v", took)
	}
	if code != 200 || !got.Stale || got.Online || got.AgeSeconds < 0 || got.AsOf == nil || got.OfflineSince == nil || !got.OfflineSince.Equal(mb.Since) {
		t.Fatalf("stale read: %d %s", code, raw)
	}
	if !strings.Contains(got.Note, "offline since "+mb.Since.UTC().Format(time.RFC3339)) {
		t.Fatalf("the note does not say since when: %q", got.Note)
	}
	if !reflect.DeepEqual(decoded(t, got.Body), decoded(t, online.Body)) {
		t.Fatalf("the stale body is not the last answer:\n %s\n %s", got.Body, online.Body)
	}

	start = time.Now()
	code, got, raw = h.read("", "work", api.PathDecisions)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("an offline read took %v", took)
	}
	if code != http.StatusServiceUnavailable || !strings.Contains(got.Error, "offline since "+mb.Since.UTC().Format(time.RFC3339)) || got.Stale {
		t.Fatalf("offline read with no last answer: %d %s", code, raw)
	}

	// A worker that never linked says so.
	h.addWorker("home")
	if code, got, raw := h.read("", "home", api.PathDecisions); code != http.StatusServiceUnavailable || !strings.Contains(got.Error, "never linked") {
		t.Fatalf("a worker that never linked: %d %s", code, raw)
	}
}

// blockStore holds a worker's workspace read made for the controller until the call's
// context ends, and says when it ended.
type blockStore struct {
	*sqlite.DB
	ended chan time.Time
}

func (b *blockStore) ForTenant(id int64) store.Store {
	return &blockView{Store: b.DB.ForTenant(id), ended: b.ended}
}

type blockView struct {
	store.Store
	ended chan time.Time
}

func (b *blockView) Workspaces(ctx context.Context) ([]store.Workspace, error) {
	if principalOf(ctx).Role == RoleLinkCall {
		select {
		case <-ctx.Done():
			b.ended <- time.Now()
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return b.Store.Workspaces(ctx)
}

// A call past its deadline is given up by the controller, which answers 504, and by the
// worker, whose handler's context ends with the deadline; the link carries on.
func TestCallPastItsDeadlineIsAbandonedOnBothEnds(t *testing.T) {
	fastLink(t)
	old := linkCallTimeout
	linkCallTimeout = 300 * time.Millisecond
	t.Cleanup(func() { linkCallTimeout = old })
	h := newControllerRig(t)
	bs := &blockStore{ended: make(chan time.Time, 1)}
	m := h.workerWith(t, "", func(db *sqlite.DB) store.Store { bs.DB = db; return bs })
	_, _, lane, _ := seedWork(t, m)
	linked(t, h, m)

	start := time.Now()
	code, got, raw := h.read("", "work", api.PathWorkspaces)
	took := time.Since(start)
	if code != http.StatusGatewayTimeout || !strings.Contains(got.Error, "did not answer within") {
		t.Fatalf("a slow read: %d %s", code, raw)
	}
	if took < linkCallTimeout || took > linkCallTimeout+time.Second {
		t.Fatalf("the controller gave up after %v, not its deadline of %v", took, linkCallTimeout)
	}
	select {
	case at := <-bs.ended:
		if d := at.Sub(start); d > linkCallTimeout+time.Second {
			t.Fatalf("the worker gave up after %v", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the worker never gave the call up")
	}
	h.s.cluster.mu.Lock()
	n := len(h.s.cluster.links["work"].pending)
	h.s.cluster.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d calls still pending at the controller", n)
	}
	// The link is still up and answers the next read.
	if code, _, raw := h.read("", "work", fmt.Sprintf("%s?lane_id=%d", api.PathRuns, lane)); code != 200 {
		t.Fatalf("the read after: %d %s", code, raw)
	}
}

// The worker serves only the paths it lists, whatever the controller sends: through the
// controller, and as raw calls.
func TestWorkerRefusesCallsNotOnItsList(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	m := h.worker(t, "")
	seedWork(t, m)
	linked(t, h, m)
	for _, p := range []string{api.PathConfig, api.PathStatus, api.PathLanes + "/1/conversation", api.PathFeed, api.PathWaiting} {
		code, got, raw := h.read("", "work", p)
		if code != http.StatusForbidden || !got.Online || !strings.Contains(got.Error, "this worker does not serve GET "+p) {
			t.Errorf("%s through the controller: %d %s", p, code, raw)
		}
	}
	ctx := context.Background()
	for _, c := range []struct{ method, path string }{
		{"HEAD", api.PathLanes}, {"DELETE", api.PathWebSessions}, {"PUT", api.PathRuns},
		{"POST", api.PathLanes + "/1/scope"}, {"POST", api.PathLanes + "/1/gate"}, {"POST", api.PathRuns + "/1/fix"}, {"POST", api.PathRepos},
		{"POST", api.PathRequests + "/1/route"}, {"POST", api.PathQuestions + "/1/skip"}, {"POST", api.PathConfigPreview},
		{"GET", api.PathRuns + "/1/stop"}, {"POST", api.PathDecisions},
		{"GET", api.PathRuns + "/../config"}, {"GET", "/v1/%63onfig"}, {"GET", "//v1/lanes"},
		{"GET", "http://elsewhere" + api.PathLanes}, {"GET", api.PathLanes + "/"}, {"GET", api.PathRuns + "/1/../2"},
		{"GET", "/v1/runs/1#x"}, {"GET", ""}, {"GET", "lanes"}, {"PUT", api.PathConfig},
	} {
		reply, ok := m.s.serveCall(ctx, api.LinkFrame{Type: api.FrameCall, CallID: "c", DeadlineMS: 5000, Method: c.method, Path: c.path})
		if !ok || reply.Status != http.StatusForbidden || reply.CallID != "c" {
			t.Errorf("%s %s as a raw call: %+v %s", c.method, c.path, reply, reply.Body)
		}
	}
	// And a listed path, with a query, is served.
	if reply, _ := m.s.serveCall(ctx, api.LinkFrame{Type: api.FrameCall, CallID: "c", DeadlineMS: 5000, Method: "GET", Path: api.PathDecisions + "?state=open"}); reply.Status != 200 {
		t.Errorf("a listed path: %+v %s", reply, reply.Body)
	}
}

// The allow list is the router's: each read on it is a GET the worker serves and a viewer
// may make, each action a POST a member may take and no more; and the principal a read
// runs as cannot write.
func TestLinkCallListIsReadOnlyRoutes(t *testing.T) {
	s, _ := newServer(t)
	routes := allRoutes(s)
	for c, pats := range linkCallPaths {
		for _, p := range pats {
			if !slices.Contains(routes, p) {
				t.Errorf("%s lists %s, which the router does not serve", c, p)
			}
			switch c {
			case api.CapRead:
				if !strings.HasPrefix(p, "GET ") || routeRules[p] != viewer {
					t.Errorf("%s lists %s, which is not a viewer's read", c, p)
				}
			case api.CapAct:
				if !strings.HasPrefix(p, "POST ") || routeRules[p] != member {
					t.Errorf("%s lists %s, which is not a member's action", c, p)
				}
			default:
				t.Errorf("a capability no worker grants: %s", c)
			}
		}
	}
	if len(linkCallPaths[api.CapAct]) != 10 {
		t.Fatalf("the act list grew: %v", linkCallPaths[api.CapAct])
	}
	p := principal{Role: RoleLinkCall, tenant: store.DefaultTenantID, tenantSlug: "default", role: linkCallRole}
	if roleVerdict(p, member) == "" || roleVerdict(p, viewer) != "" {
		t.Fatalf("the link principal's rights: member %q, viewer %q", roleVerdict(p, member), roleVerdict(p, viewer))
	}
	if linkCallRole != auth.RoleViewer {
		t.Fatalf("the link principal is a %s", linkCallRole)
	}
}

// A worker from before reads names no read capability: a read of it says it does not
// serve reads, as a note, not an error.
func TestOlderWorkerDoesNotSupportReads(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	m := h.worker(t, "")
	m.join(h.addWorker("work"))
	f, _ := m.s.loadLink()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, f.URL+api.PathClusterLink, &websocket.DialOptions{
		HTTPClient: h.client,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + f.Credential}, api.DaemonIDHeader: {m.s.DaemonID()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","daemon_id":"`+m.s.DaemonID()+`","version":"0.9.0","api_level":1,"capabilities":["status","repos"]}`))
	var hello api.LinkFrame
	if err := readFrame(ctx, conn, &hello); err != nil {
		t.Fatal(err)
	}
	calls := make(chan api.LinkFrame, 1)
	go func() {
		for {
			var fr api.LinkFrame
			if err := readFrame(ctx, conn, &fr); err != nil {
				return
			}
			if fr.Type == api.FrameCall {
				calls <- fr
			}
		}
	}()
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"status"}`))
	eventually(t, "the old worker online", func() bool { mb, _ := workerOf(h.cluster(), "work"); return mb.Online })
	code, got, raw := h.read("", "work", api.PathLanes)
	if code != 200 || !got.Unsupported || got.Error != "" || !strings.Contains(got.Note, "0.9.0") || !strings.Contains(got.Note, "does not serve reads") {
		t.Fatalf("a read of an old worker: %d %s", code, raw)
	}
	select {
	case fr := <-calls:
		t.Fatalf("the old worker was sent a call: %+v", fr)
	default:
	}
}

// A caller reads only the workers of its own tenant: another tenant's worker answers as
// one that does not exist, online or offline, with or without a last answer.
func TestWorkerReadsStayInTheirTenant(t *testing.T) {
	fastLink(t)
	ts := &tenantStore{}
	ts.tenant.Store(2)
	h := newControllerRigWith(t, func(db *sqlite.DB) store.Store { ts.DB = db; return ts })
	m := h.worker(t, "")
	seedWork(t, m)
	stop := linked(t, h, m)
	if code, got, raw := h.read("acme", "work", api.PathDecisions); code != 200 || got.Status != 200 {
		t.Fatalf("a read in the worker's own tenant: %d %s", code, raw)
	}
	same := func(when string) {
		t.Helper()
		c1, _, a1 := h.read("", "work", api.PathDecisions)
		c2, _, a2 := h.read("", "nobody", api.PathDecisions)
		if c1 != http.StatusNotFound || c1 != c2 || strings.Replace(a1, "no worker work", "no worker nobody", 1) != a2 {
			t.Fatalf("%s, another tenant's worker answers unlike none:\n %d %s\n %d %s", when, c1, a1, c2, a2)
		}
	}
	same("online")
	stop()
	eventually(t, "offline", func() bool { mb, _ := workerOf(h.cluster(), "work"); return !mb.Online })
	same("offline, with a last answer in its own tenant")
	if code, got, _ := h.read("acme", "work", api.PathDecisions); code != 200 || !got.Stale {
		t.Fatalf("the stale read in its own tenant: %d %+v", code, got)
	}
}
