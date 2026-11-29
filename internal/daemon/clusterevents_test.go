package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/store/sqlite"
)

// get is a GET on the controller as the operator in the tenant named ("" for the
// default), decoded into out, and the raw answer.
func (n *node) get(tenant, path string, out any) (int, string) {
	n.t.Helper()
	req, _ := http.NewRequest("GET", n.loop.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+n.s.Token)
	if tenant != "" {
		req.Header.Set(api.TenantHeader, tenant)
	}
	resp, err := readClient.Do(req)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil {
		json.Unmarshal(raw, out)
	}
	return resp.StatusCode, string(raw)
}

// workerItems are the controller's Waiting on you items from workers, in the tenant.
func (n *node) workerItems(tenant string) []api.WaitingItem {
	var w api.Waiting
	n.get(tenant, api.PathWaiting, &w)
	var out []api.WaitingItem
	for _, it := range w.Items {
		if it.Worker != "" {
			out = append(out, it)
		}
	}
	return out
}

// workerFeed are the controller's feed items in the tenant that a worker sent.
func (n *node) workerFeed(tenant string) []store.FeedItem {
	var f api.Feed
	n.get(tenant, api.PathFeed+"?after=0", &f)
	var out []store.FeedItem
	for _, it := range f.Items {
		if strings.HasPrefix(it.Text, "on work: ") {
			out = append(out, it)
		}
	}
	return out
}

// ask makes a decision on the worker, for its run, as the run's agent does: a decision row
// and its feed item.
func (w *actingWorker) ask(t *testing.T, run int64, q string) store.Decision {
	t.Helper()
	d, err := w.st.CreateDecision(context.Background(), store.Decision{RunID: run, Question: q, Options: []string{"blue", "red"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.AddFeed(context.Background(), store.FeedDecision, "run asks: "+q, d.ID); err != nil {
		t.Fatal(err)
	}
	return d
}

// startOne opens a lane on the worker through the controller and runs the agent in it once.
func startOne(t *testing.T, h *controllerRig, w *actingWorker) (lane int64, run api.RunView) {
	t.Helper()
	lane = h.openLane(t, "", w)
	_, got, raw := h.act("", "", "work", api.PathRuns, dispatch.StartRequest{LaneID: lane, Agent: "cursor", Prompt: "go"}, "")
	json.Unmarshal(got.Body, &run)
	if run.ID == 0 {
		t.Fatalf("start: %s", raw)
	}
	h.runDone(t, run.ID)
	return lane, run
}

// A worker's run outcome and decision reach the controller's feed and Waiting on you
// within a second; the decision is answered at the controller and reaches the run; and
// the controller knows which worker the lane is on, online or not.
func TestWorkerEventsAtTheController(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	_, run := startOne(t, h, w)
	eventually(t, "the run's outcome in the controller's feed", func() bool {
		for _, it := range h.workerFeed("") {
			if it.Kind == store.FeedRunPassed && it.Ref == 0 {
				return true
			}
		}
		return false
	})

	made := time.Now()
	d := w.ask(t, run.ID, "which colour")
	var item api.WaitingItem
	for time.Since(made) < 3*time.Second {
		if its := h.workerItems(""); len(its) == 1 {
			item = its[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if took := time.Since(made); item.DecisionID != d.ID || took > time.Second {
		t.Fatalf("the worker's decision at the controller after %v: %+v", took, item)
	}
	if item.Worker != "work" || item.ID != fmt.Sprintf("work:D%d", d.ID) || item.Kind != api.WaitingDecision || item.Lane != "feat-x" || item.Title != "which colour" {
		t.Fatalf("the waiting item: %+v", item)
	}
	var wv api.Waiting
	h.get("", api.PathWaiting, &wv)
	if wv.Counts.Decisions != 1 {
		t.Fatalf("counts: %+v", wv.Counts)
	}
	eventually(t, "the decision in the controller's feed", func() bool {
		for _, it := range h.workerFeed("") {
			if it.Kind == store.FeedDecision && strings.Contains(it.Text, "which colour") && it.Ref == 0 {
				return true
			}
		}
		return false
	})

	// Answered at the controller, through the worker, by the item's own ids.
	tok := h.deskFor(t, "olive", true)
	if code, _, raw := h.act(tok, "", item.Worker, fmt.Sprintf("%s/%d/answer", api.PathDecisions, item.DecisionID), api.Answer{Answer: "blue"}, ""); code != 200 {
		t.Fatalf("answer: %d %s", code, raw)
	}
	eventually(t, "the answer at the run, and the item gone", func() bool {
		b, _ := os.ReadFile(w.prompts)
		cur, _ := w.st.Decision(context.Background(), d.ID)
		return strings.Contains(string(b), "blue") && cur.AnswerRun != 0 && len(h.workerItems("")) == 0
	})

	// The lane's worker, from the store: by name, in GET /v1/cluster, and for the guard.
	var rt api.WorkerRoute
	if code, raw := h.get("", api.PathClusterRoute+"?origin="+appOrigin+"&lane=feat-x", &rt); code != 200 || rt.Worker != "work" || rt.Why != "the lane's own worker" {
		t.Fatalf("the lane's route: %d %s", code, raw)
	}
	if mb, _ := workerOf(h.cluster(), "work"); len(mb.Lanes) != 1 || mb.Lanes[0].Name != "feat-x" || mb.Lanes[0].Origin != "gitlab.example.com/g/app" {
		t.Fatalf("the worker's lanes: %+v", mb.Lanes)
	}
	if code, raw := h.get("", api.PathClusterRoute+"?origin="+appOrigin+"&lane=nope", nil); code != http.StatusNotFound {
		t.Fatalf("a lane no worker has: %d %s", code, raw)
	}
}

// The lanes the store records stay with an offline worker: the lane still routes to it
// (and is refused, since it is offline), and the controller still runs no agent of its
// own for the repo.
func TestLaneMapOutlivesTheLink(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	stop := linkAs(t, h, w.node, "work")
	h.openLane(t, "", w)
	eventually(t, "the lane with its origin", func() bool {
		mb, _ := workerOf(h.cluster(), "work")
		return len(mb.Lanes) == 1 && mb.Lanes[0].Origin != ""
	})
	stop()
	eventually(t, "offline", func() bool { mb, _ := workerOf(h.cluster(), "work"); return !mb.Online })
	if code, raw := h.get("", api.PathClusterRoute+"?origin="+appOrigin+"&lane=feat-x", nil); code != http.StatusConflict || !strings.Contains(raw, "work") {
		t.Fatalf("an offline lane's route: %d %s", code, raw)
	}
	if mb, _ := workerOf(h.cluster(), "work"); len(mb.Lanes) != 1 {
		t.Fatalf("an offline worker's lanes: %+v", mb.Lanes)
	}
	h.s.Runner = &dispatch.Runner{Store: h.st, Config: h.s.LiveConfig(), Dir: h.home + "/runs", Log: h.s.Log}
	ws, _ := h.st.SaveWorkspace(context.Background(), store.Workspace{Name: "here", Path: h.home + "/here"}, []store.Repo{{Name: "app", Path: h.home + "/here/app", Remote: "https://gitlab.example.com/g/app"}})
	repos, _ := h.st.Repos(context.Background(), ws.ID)
	l, _ := h.st.CreateLane(context.Background(), store.Lane{RepoID: repos[0].ID, Name: "local", Branch: "local", Worktree: h.home + "/wt", State: store.LaneOpen, Scope: []string{"a/**"}})
	code, raw := h.post(api.PathRuns, dispatch.StartRequest{LaneID: l.ID, Agent: "cursor", Prompt: "x"})
	if code != http.StatusConflict || !strings.Contains(raw, "served by worker work") {
		t.Fatalf("a local start in an offline worker's repo: %d %s", code, raw)
	}
}

// post is a POST on the controller as the operator, and the raw answer.
func (n *node) post(path string, body any) (int, string) {
	n.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", n.loop.URL+path, strings.NewReader(string(b)))
	req.Header.Set("Authorization", "Bearer "+n.s.Token)
	resp, err := readClient.Do(req)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// A reconnect files nothing twice and loses nothing made while the link was down; a
// frame sent again files nothing.
func TestReconnectFilesNothingTwice(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	stop := linkAs(t, h, w.node, "work")
	_, run := startOne(t, h, w)
	w.ask(t, run.ID, "first")
	eventually(t, "the first decision filed", func() bool {
		for _, it := range h.workerFeed("") {
			if strings.Contains(it.Text, "first") {
				return true
			}
		}
		return false
	})
	before := len(h.workerFeed(""))

	stop()
	eventually(t, "offline", func() bool { mb, _ := workerOf(h.cluster(), "work"); return !mb.Online })
	w.ask(t, run.ID, "made while offline")
	restart := w.s.StartCluster(context.Background())
	defer restart()
	eventually(t, "online again", func() bool { mb, _ := workerOf(h.cluster(), "work"); return mb.Online })
	eventually(t, "the offline decision filed", func() bool { return len(h.workerFeed("")) == before+1 })
	time.Sleep(6 * linkEventsEvery)
	if n := len(h.workerFeed("")); n != before+1 {
		t.Fatalf("%d items from the worker after a reconnect, want %d", n, before+1)
	}

	// The same items sent again file nothing.
	var f api.Feed
	w.get("", api.PathFeed+"?after=0", &f)
	var again []api.LinkFeedItem
	for _, it := range f.Items {
		again = append(again, api.LinkFeedItem{ID: it.ID, Kind: it.Kind, Text: it.Text, Created: it.Created})
	}
	h.s.cluster.mu.Lock()
	l := h.s.cluster.links["work"]
	h.s.cluster.mu.Unlock()
	h.s.takeEvents(context.Background(), h.s.workerStore(), "work", l, api.LinkFrame{Type: api.FrameEvents, Feed: again, FeedEpoch: w.s.feedEpoch(context.Background())})
	if n := len(h.workerFeed("")); n != before+1 {
		t.Fatalf("%d items after a frame sent again, want %d", n, before+1)
	}
}

// Another tenant sees none of a worker's events: not in its feed, its feed's stream, its
// Waiting on you or its desk's items, and not its lanes; the worker's own tenant does.
func TestWorkerEventsStayInTheirTenant(t *testing.T) {
	fastLink(t)
	ts := &tenantStore{}
	ts.tenant.Store(2)
	h := newControllerRigWith(t, func(db *sqlite.DB) store.Store { ts.DB = db; return ts })
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	code, got, raw := h.act("", "acme", "work", api.PathLanes, map[string]any{"repo_id": w.repo, "name": "feat-x", "scope": []string{"src/**"}}, "")
	var opened struct {
		ID int64 `json:"id"`
	}
	json.Unmarshal(got.Body, &opened)
	if code != 200 || opened.ID == 0 {
		t.Fatalf("open in acme: %d %s", code, raw)
	}
	r, _ := w.st.CreateRun(context.Background(), store.Run{LaneID: opened.ID, Agent: "cursor", State: store.RunFailed})
	w.ask(t, r.ID, "secret question")
	eventually(t, "the decision in acme", func() bool { return len(h.workerItems("acme")) == 1 && len(h.workerFeed("acme")) >= 1 })
	if its := h.workerItems(""); len(its) != 0 {
		t.Fatalf("the default tenant's Waiting on you: %+v", its)
	}
	if fs := h.workerFeed(""); len(fs) != 0 {
		t.Fatalf("the default tenant's feed: %+v", fs)
	}
	mine, _ := h.st.ForTenant(store.DefaultTenantID).Feed(context.Background(), 0, 1000)
	for _, it := range defaultTenantItems(h.st, 0, append(mine, store.FeedItem{ID: 1 << 40})) {
		if strings.Contains(it.Text, "on work") || strings.Contains(it.Text, "secret question") {
			t.Fatalf("the default tenant's desk would wake for: %+v", it)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.loop.URL+api.PathFeedStream, nil)
	req.Header.Set("Authorization", "Bearer "+h.s.Token)
	req.Header.Set("Last-Event-ID", "0")
	if resp, err := http.DefaultClient.Do(req); err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(b), "secret question") || strings.Contains(string(b), "on work") {
			t.Fatalf("the default tenant's feed stream: %s", b)
		}
	}
	if code, _ := h.get("", api.PathClusterRoute+"?origin="+appOrigin+"&lane=feat-x", nil); code != http.StatusNotFound {
		t.Fatalf("the default tenant routes to acme's lane: %d", code)
	}
	if code, _ := h.get("acme", api.PathClusterRoute+"?origin="+appOrigin+"&lane=feat-x", nil); code != 200 {
		t.Fatalf("acme's own lane route: %d", code)
	}
}

// A worker from before events sends none, and one that sends events without naming the
// capability has them dropped.
func TestOlderWorkerSendsNoEvents(t *testing.T) {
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
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","daemon_id":"`+m.s.DaemonID()+`","version":"0.9.2","api_level":1,"capabilities":["status","repos","read","act"]}`))
	var hello api.LinkFrame
	if err := readFrame(ctx, conn, &hello); err != nil || !strings.Contains(strings.Join(hello.Capabilities, ","), api.CapEvents) {
		t.Fatalf("the controller's hello: %+v %v", hello, err)
	}
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"status"}`))
	eventually(t, "the old worker online", func() bool { mb, _ := workerOf(h.cluster(), "work"); return mb.Online })
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"events","feed":[{"id":3,"kind":"decision","text":"sneaky","created":"2026-11-28T00:00:00Z"}]}`))
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"waiting","waiting_items":[{"kind":"decision","action":"answer","decision_id":3,"title":"sneaky"}],"lanes":[{"id":1,"name":"x","origin":"g/x"}]}`))
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"status","runs_going":2}`))
	eventually(t, "the frames read", func() bool { mb, _ := workerOf(h.cluster(), "work"); return mb.RunsGoing == 2 })
	if fs := h.workerFeed(""); len(fs) != 0 {
		t.Fatalf("an old worker's events were filed: %+v", fs)
	}
	if its := h.workerItems(""); len(its) != 0 {
		t.Fatalf("an old worker's waiting items: %+v", its)
	}
	if mb, _ := workerOf(h.cluster(), "work"); len(mb.Lanes) != 0 {
		t.Fatalf("an old worker's lanes: %+v", mb.Lanes)
	}
}

// Every events and waiting frame fits the smaller of the two read limits, whatever its
// fields hold: events frames split the rest into the next, losing none; a waiting frame
// leaves out trailing items and lanes, and counts them.
func TestEventFramesFit(t *testing.T) {
	// "<" is the longest a byte marshals to (<), so these are the biggest fields.
	big := strings.Repeat("<", 5*api.MaxEventText)
	var items []store.FeedItem
	for i := range 200 {
		items = append(items, store.FeedItem{ID: int64(i + 1), Kind: store.FeedDecision, Text: big, Created: time.Now()})
	}
	seen, after := map[int64]int{}, int64(0)
	for rest := items; len(rest) > 0; {
		f, last, _ := eventsFrame(rest, after, strings.Repeat("e", 36))
		if n := frameSize(f); n > api.MaxEventFrame || n > api.LinkReadLimit || n > api.LinkReplyLimit {
			t.Fatalf("an events frame of %d bytes", n)
		}
		if len(f.Feed) == 0 {
			t.Fatal("an events frame with room for nothing")
		}
		for _, it := range f.Feed {
			seen[it.ID]++
		}
		for len(rest) > 0 && rest[0].ID <= last {
			rest = rest[1:]
		}
		after = last
	}
	for _, it := range items {
		if seen[it.ID] != 1 {
			t.Fatalf("item %d sent %d times", it.ID, seen[it.ID])
		}
	}

	f := api.LinkFrame{Type: api.FrameWaiting}
	for i := range api.MaxWaitingItems {
		f.WaitingItems = append(f.WaitingItems, cutItem(api.WaitingItem{Kind: api.WaitingDecision, Action: big, DecisionID: int64(i + 1), Repo: big, Lane: big, Title: big, Detail: big, Since: time.Now()}))
	}
	for i := range api.MaxLinkLanes {
		f.Lanes = append(f.Lanes, api.LinkLane{ID: int64(i + 1), Name: cut(big, api.MaxLaneText), Origin: cut(big, api.MaxLaneText)})
	}
	fitWaiting(&f)
	if n := frameSize(f); n > api.MaxEventFrame || n > api.LinkReadLimit {
		t.Fatalf("a waiting frame of %d bytes", n)
	}
	if f.WaitingTruncated+len(f.WaitingItems) != api.MaxWaitingItems || f.LanesTruncated+len(f.Lanes) != api.MaxLinkLanes || f.WaitingTruncated == 0 {
		t.Fatalf("kept %d items (%d left out) and %d lanes (%d left out)", len(f.WaitingItems), f.WaitingTruncated, len(f.Lanes), f.LanesTruncated)
	}
}

// A worker whose feed ids went back (its store restored or replaced) has its new events
// filed, not taken for ones filed before.
func TestReplacedStoreIsFiledAgain(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	stop := linkAs(t, h, w.node, "work")
	_, run := startOne(t, h, w)
	w.ask(t, run.ID, "before")
	filed := func(text string) func() bool {
		return func() bool {
			for _, it := range h.workerFeed("") {
				if strings.Contains(it.Text, text) {
					return true
				}
			}
			return false
		}
	}
	eventually(t, "the first decision filed", filed("before"))

	raw, err := sql.Open("sqlite", filepath.Join(w.home, "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for i, wipe := range [][]string{
		{`DELETE FROM feed`}, // its ids went back, as a restore does
		{`DELETE FROM feed`, `DELETE FROM settings WHERE key = '` + feedEpochKey + `'`}, // a new store
	} {
		stop()
		eventually(t, "offline", func() bool { mb, _ := workerOf(h.cluster(), "work"); return !mb.Online })
		for _, q := range wipe {
			if _, err := raw.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		text := fmt.Sprintf("after wipe %d", i)
		w.ask(t, run.ID, text)
		stop = w.s.StartCluster(context.Background())
		eventually(t, text+" filed", filed(text))
	}
	stop()
}
