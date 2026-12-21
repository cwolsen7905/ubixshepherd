package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/workspace"
)

// A read of a repo two workers hold goes to the primary worker when it is online with
// it, else to the freshest copy; a worker named by the caller wins; every holder is
// listed, the chosen one first.
func TestRouteReadChoosesTheWorker(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	stops := map[string]func(){}
	for _, name := range []string{"alpha", "beta"} {
		m := h.worker(t, "")
		m.saveRepos("ws", store.Repo{Name: "app", Remote: appOrigin})
		stops[name] = linkAs(t, h, m, name)
	}
	// The workers' repos are not real checkouts, so their fetch times are set here.
	fetched := func(worker, at string) {
		h.s.cluster.mu.Lock()
		defer h.s.cluster.mu.Unlock()
		l := h.s.cluster.links[worker]
		for i := range l.repos {
			l.repos[i].Fetched = at
		}
	}
	fetched("alpha", "2026-12-21T09:00:00Z")
	fetched("beta", "2026-12-21T10:00:00Z")

	route := func(q string) (int, api.WorkerRoute, string) {
		req, _ := http.NewRequest("GET", h.loop.URL+api.PathClusterRoute+"?for=read&"+q, nil)
		req.Header.Set("Authorization", "Bearer "+h.s.Token)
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

	code, got, raw := route("repo=app")
	if code != 200 || got.Worker != "beta" || got.Why != "the most recently fetched copy" || got.Repo != "app" || got.Fetched != "2026-12-21T10:00:00Z" {
		t.Fatalf("the freshest copy: %d %s", code, raw)
	}
	if len(got.Candidates) != 2 || got.Candidates[0].Worker != "beta" || got.Candidates[1].Worker != "alpha" || len(got.Others) != 1 {
		t.Fatalf("candidates: %s", raw)
	}
	if code, got, raw := route("origin=" + appOrigin + "&worker=alpha"); code != 200 || got.Worker != "alpha" || got.Why != "the worker you chose" {
		t.Fatalf("a chosen worker: %d %s", code, raw)
	}

	cfg := h.s.LiveConfig()
	cfg.Cluster.PrimaryWorker = "alpha"
	h.s.live.Store(&cfg)
	if code, got, raw := route("repo=app"); code != 200 || got.Worker != "alpha" || got.Why != "the repo's primary worker" || !got.Candidates[0].Primary {
		t.Fatalf("the primary worker: %d %s", code, raw)
	}
	cfg.Cluster.PrimaryWorker = "gamma"
	h.s.live.Store(&cfg)
	if code, got, raw := route("repo=app"); code != 200 || got.Worker != "beta" || got.Why != "the most recently fetched copy: the primary worker gamma is not online with it" {
		t.Fatalf("an offline primary: %d %s", code, raw)
	}

	if code, _, raw := route("repo=nope"); code != 404 {
		t.Fatalf("a repo no worker has: %d %s", code, raw)
	}
	if code, _, raw := route("repo=app&worker=gamma"); code != 409 {
		t.Fatalf("a worker without the repo: %d %s", code, raw)
	}
	if code, _, raw := route(""); code != 400 {
		t.Fatalf("no repo named: %d %s", code, raw)
	}

	// A lane's files come from the lane's own worker, over the primary and the freshest
	// copy; a lane no worker has is 404, and one whose worker is offline 409.
	cfg.Cluster.PrimaryWorker = "beta"
	h.s.live.Store(&cfg)
	ms := h.s.workerStore()
	if err := ms.AddWorkerLane(context.Background(), "alpha", store.DefaultTenantID, store.WorkerLane{ID: 7, Name: "feat-docs", Origin: workspace.NormalizeRemote(appOrigin)}); err != nil {
		t.Fatal(err)
	}
	if code, got, raw := route("repo=app&lane=feat-docs"); code != 200 || got.Worker != "alpha" || got.Why != "the lane's own worker" || got.Candidates[0].Worker != "alpha" {
		t.Fatalf("a lane's own worker: %d %s", code, raw)
	}
	if code, _, raw := route("repo=app&lane=nope"); code != 404 {
		t.Fatalf("a lane no worker has: %d %s", code, raw)
	}
	stops["alpha"]()
	eventually(t, "alpha offline", func() bool { mb, _ := workerOf(h.cluster(), "alpha"); return !mb.Online })
	if code, _, raw := route("repo=app&lane=feat-docs"); code != 409 {
		t.Fatalf("a lane whose worker is offline: %d %s", code, raw)
	}
}

// A worker reports when it last fetched a repo, by the repo's FETCH_HEAD.
func TestLastFetch(t *testing.T) {
	dir := t.TempDir()
	if lastFetch(dir) != "" {
		t.Fatal("a repo never fetched has a fetch time")
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, ".git", "FETCH_HEAD")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(f, at, at); err != nil {
		t.Fatal(err)
	}
	if got := lastFetch(dir); got != "2026-12-21T10:00:00Z" {
		t.Fatalf("lastFetch = %q", got)
	}
}
