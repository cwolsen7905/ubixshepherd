package daemon

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/store/sqlite"
	"github.com/ubixsys/ubixshepherd/internal/workspace"
)

// routeAs is GET /v1/cluster/route with the query, as the token, in the tenant when one is
// named.
func (h *controllerRig) routeAs(t *testing.T, tok, tenant string, q url.Values) (int, api.WorkerRoute, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", h.loop.URL+api.PathClusterRoute+"?"+q.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	if tenant != "" {
		req.Header.Set(api.TenantHeader, tenant)
	}
	resp, err := readClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out api.WorkerRoute
	json.Unmarshal(raw, &out)
	return resp.StatusCode, out, string(raw)
}

// The route finds the worker that holds a repo by its origin in any form or by its name
// there, and answers with the worker's name for the repo. With two workers holding it, a
// lane's work goes to the lane's worker; anything else to the tenant's primary worker
// for the repo while it is online, else to the one that fetched it last; a worker the
// caller names wins.
func TestRouteByNameAndPrimaryWorker(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	tok := h.deskFor(t, "olive", true)
	norm := workspace.NormalizeRemote(appOrigin)

	for _, ref := range []string{"app", appOrigin, norm, "https://" + norm + ".git"} {
		code, got, raw := h.routeAs(t, tok, "", url.Values{"origin": {ref}})
		if code != 200 || got.Worker != "work" || got.Repo != "app" || got.Origin != norm {
			t.Fatalf("route %q: %d %s", ref, code, raw)
		}
	}
	if code, _, raw := h.routeAs(t, tok, "", url.Values{"origin": {"nothing"}}); code != http.StatusNotFound {
		t.Fatalf("a repo no worker has: %d %s", code, raw)
	}

	// A lane opened on work fetches there; home holds the repo too and never fetched it.
	h.openNamed(t, tok, w, "feat-a", "src/**")
	home := newActingWorker(t, h, nil)
	linkAs(t, h, home.node, "home")
	eventually(t, "work's fetch reported", func() bool {
		mb, _ := workerOf(h.cluster(), "work")
		return len(mb.Repos) == 1 && !mb.Repos[0].Fetched.IsZero()
	})
	code, got, raw := h.routeAs(t, tok, "", url.Values{"origin": {"app"}})
	if code != 200 || got.Worker != "work" || !strings.Contains(got.Why, "fetched the repo last") || len(got.Others) != 1 || got.Others[0] != "home" {
		t.Fatalf("the freshest of two workers: %d %s", code, raw)
	}
	// The tenant's primary worker wins while it is online: the cluster's, then the repo's.
	cfg := h.s.LiveConfig()
	cfg.Cluster.PrimaryWorker = "home"
	h.s.live.Store(&cfg)
	if code, got, raw := h.routeAs(t, tok, "", url.Values{"origin": {"app"}}); code != 200 || got.Worker != "home" || got.Why != "the tenant's primary worker for the repo" {
		t.Fatalf("the primary worker: %d %s", code, raw)
	}
	cfg.Repos = map[string]config.Profile{"app": {PrimaryWorker: "work"}}
	h.s.live.Store(&cfg)
	if code, got, raw := h.routeAs(t, tok, "", url.Values{"origin": {"app"}}); code != 200 || got.Worker != "work" {
		t.Fatalf("the repo's own primary worker: %d %s", code, raw)
	}
	cfg.Repos = nil
	cfg.Cluster.PrimaryWorker = "elsewhere"
	h.s.live.Store(&cfg)
	if code, got, raw := h.routeAs(t, tok, "", url.Values{"origin": {"app"}}); code != 200 || got.Worker != "work" {
		t.Fatalf("a primary worker that is not online with the repo: %d %s", code, raw)
	}
	// The lane's work goes to its worker, and a worker named wins.
	cfg.Cluster.PrimaryWorker = "home"
	h.s.live.Store(&cfg)
	if code, got, raw := h.routeAs(t, tok, "", url.Values{"origin": {"app"}, "lane": {"feat-a"}}); code != 200 || got.Worker != "work" {
		t.Fatalf("the lane's own worker: %d %s", code, raw)
	}
	if code, got, raw := h.routeAs(t, tok, "", url.Values{"origin": {"app"}, "worker": {"work"}}); code != 200 || got.Worker != "work" || got.Repo != "app" {
		t.Fatalf("a worker named: %d %s", code, raw)
	}
}

// Another tenant's caller is never routed to the worker, by origin or by name, and cannot
// pin it.
func TestRouteStaysInItsTenant(t *testing.T) {
	fastLink(t)
	ts := &tenantStore{}
	ts.tenant.Store(2)
	h := newControllerRigWith(t, func(db *sqlite.DB) store.Store { ts.DB = db; return ts })
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	for _, q := range []url.Values{
		{"origin": {"app"}},
		{"origin": {appOrigin}},
		{"origin": {"app"}, "worker": {"work"}},
	} {
		code, got, raw := h.routeAs(t, h.s.Token, "", q)
		if code == 200 || got.Worker != "" {
			t.Fatalf("another tenant routed %v: %d %s", q, code, raw)
		}
	}
	if code, got, raw := h.routeAs(t, h.s.Token, "acme", url.Values{"origin": {"app"}}); code != 200 || got.Worker != "work" {
		t.Fatalf("its own tenant: %d %s", code, raw)
	}
}

// A lane opened on a worker for a next-up item of the controller: the item stays the
// controller's (the worker never sees its id), is checked and linked there by the lane's
// name, shows started on that worker, and cannot be started a second time.
func TestNextItemStartsOnAWorker(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	tok := h.deskFor(t, "olive", true)
	var it api.NextItemView
	if code := h.call("POST", api.PathNext, api.NextAdd{Title: "review for bugs", Repo: workspace.NormalizeRemote(appOrigin)}, &it); code != 200 {
		t.Fatalf("add an item: %d", code)
	}
	// The worker has an item of its own with that id, which the open must not touch.
	own, err := w.st.AddNextItem(t.Context(), store.NextItem{Title: "the worker's own"})
	if err != nil || own.ID != it.ID {
		t.Fatalf("the worker's own item: %+v %v", own, err)
	}
	open := api.OpenLaneBody{OpenRequest: fold.OpenRequest{RepoID: w.repo, Name: "review-bugs", Scope: []string{"docs/reviews/**"}, ForItem: it.ID}, Item: it.ID}
	code, got, raw := h.act(tok, "", "work", api.PathLanes, open, "k1")
	var l fold.Opened
	json.Unmarshal(got.Body, &l)
	if code != 200 || l.Name != "review-bugs" || !strings.Contains(strings.Join(l.Notes, "\n"), "linked to next-up item") {
		t.Fatalf("open for an item through the link: %d %s", code, raw)
	}
	if mine, _ := w.st.NextItem(t.Context(), own.ID); mine.LaneID != 0 || mine.Lane != "" {
		t.Fatalf("the worker's own item was linked: %+v", mine)
	}
	var v api.NextItemView
	if code := h.call("GET", api.PathNextItem(it.ID), nil, &v); code != 200 || v.State != store.NextStarted || v.Worker != "work" || v.LaneName != "review-bugs" {
		t.Fatalf("the item after its lane opened on the worker: %d %+v", code, v)
	}
	// An item that only expects a lane of that name is not taken for one started.
	var hint api.NextItemView
	if code := h.call("POST", api.PathNext, api.NextAdd{Title: "another", Repo: "app", Lane: "review-bugs"}, &hint); code != 200 || hint.State == store.NextStarted || hint.Worker != "" {
		t.Fatalf("an item expecting the lane's name: %d %+v", code, hint)
	}
	// The same open again (a retry with its key) is answered once, not refused.
	if code, _, raw := h.act(tok, "", "work", api.PathLanes, open, "k1"); code != 200 {
		t.Fatalf("a retry of the open: %d %s", code, raw)
	}
	again := open
	again.Name = "review-again"
	if code, _, raw := h.act(tok, "", "work", api.PathLanes, again, "k2"); code != http.StatusConflict || !strings.Contains(raw, "on worker work") {
		t.Fatalf("a second lane for a started item: %d %s", code, raw)
	}
	if code, _, raw := h.act(tok, "", "work", api.PathLanes, api.OpenLaneBody{OpenRequest: fold.OpenRequest{RepoID: w.repo, Name: "x", Scope: []string{"x/**"}}, Item: 999}, ""); code != http.StatusNotFound {
		t.Fatalf("an item the controller does not have: %d %s", code, raw)
	}
}

// The front desk's lean reads work through a worker's link: a search of a repo, and a
// part of a file.
func TestSearchAndPartsThroughTheLink(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	q := api.FilesQuery{Pattern: "hi", Ref: "HEAD"}
	code, got, raw := h.read("", "work", api.PathRepoFiles(w.repo, api.RepoSearchSuffix, q))
	var s fold.FileSearch
	json.Unmarshal(got.Body, &s)
	if code != 200 || len(s.Hits) != 1 || s.Hits[0].Path != "README.md" || s.Hits[0].Line != 1 {
		t.Fatalf("a search through the link: %d %s", code, raw)
	}
	code, got, raw = h.read("", "work", api.PathRepoFiles(w.repo, api.RepoFileSuffix, api.FilesQuery{Path: "README.md", Ref: "HEAD", Offset: 1, Max: 2}))
	var f fold.FileRead
	json.Unmarshal(got.Body, &f)
	if code != 200 || f.Text != "hi" || !f.Cut || f.Lines != 1 {
		t.Fatalf("a part of a file through the link: %d %s", code, raw)
	}
}
