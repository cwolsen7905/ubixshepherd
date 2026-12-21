package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/paths"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// fakeController is a controller's API, as the desk's tools see it: its cluster, its
// route, and its workers' reads and actions, each worker with one workspace "ws" holding
// "app" (origin gitlab.example.com/g/app) and one lane, feat-x. holders are the workers
// with the repo, in the route's order; tenant is the worker another tenant owns, which
// the controller answers as no worker at all.
type fakeController struct {
	t       *testing.T
	role    string
	holders []string
	tenant  string
	mu      sync.Mutex
	calls   []string
	bodies  map[string]string
}

func (f *fakeController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		if f.bodies == nil {
			f.bodies = map[string]string{}
		}
		f.bodies[r.Method+" "+r.URL.Path] = string(b)
	}
	f.mu.Unlock()
	js := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	p := r.URL.Path
	switch {
	case p == api.PathStatus:
		js(200, api.Status{})
	case p == api.PathCluster:
		js(200, api.Cluster{Role: f.role})
	case p == api.PathWorkspaces:
		js(200, []api.WorkspaceDetail{})
	case p == api.PathClusterRoute:
		q := r.URL.Query()
		origin := q.Get("origin")
		if origin != "app" && origin != "gitlab.example.com/g/app" {
			js(404, api.Error{Error: "no online worker in this tenant has " + origin})
			return
		}
		if q.Get("lane") == "unstored" {
			js(404, api.Error{Error: "no worker in this tenant has lane unstored of gitlab.example.com/g/app"})
			return
		}
		if pin := q.Get("worker"); pin != "" {
			if !strings.Contains(strings.Join(f.holders, ","), pin) {
				js(409, api.Error{Error: "the lane's worker " + pin + " is not online with gitlab.example.com/g/app"})
				return
			}
			js(200, api.WorkerRoute{Worker: pin, Why: "the lane's own worker", Origin: "gitlab.example.com/g/app", Repo: "app"})
			return
		}
		js(200, api.WorkerRoute{Worker: f.holders[0], Why: "the tenant's primary worker for the repo", Others: f.holders[1:], Origin: "gitlab.example.com/g/app", Repo: "app"})
	case strings.HasPrefix(p, api.PathClusterWorkers+"/"):
		rest := strings.TrimPrefix(p, api.PathClusterWorkers+"/")
		name, path, _ := strings.Cut(rest, "/")
		if name == f.tenant || !strings.Contains(strings.Join(f.holders, ","), name) {
			js(404, api.Error{Error: "no worker " + name})
			return
		}
		var body any
		switch path {
		case "read/workspaces":
			body = []api.WorkspaceDetail{{Workspace: store.Workspace{ID: 1, Name: "ws", Path: "/w/ws"}, Repos: []store.Repo{{ID: 7, WorkspaceID: 1, Name: "app", Path: "/w/ws/app"}}}}
		case "read/lanes":
			body = []api.LaneView{{Lane: store.Lane{ID: 3, RepoID: 7, Name: "feat-x", State: store.LaneOpen}, Repo: "app"}}
		case "act/lanes":
			body = fold.Opened{Lane: store.Lane{ID: 4, RepoID: 7, Name: "review", Branch: "review", Base: "main", Worktree: "/w/ws/app-worktrees/review", Scope: []string{"docs/**"}}}
		case "act/lanes/3/narrow":
			body = store.Lane{ID: 3, RepoID: 7, Name: "feat-x", State: store.LaneOpen, Scope: []string{"src/a/**"}}
		case "act/lanes/3/widen":
			body = store.Lane{ID: 3, RepoID: 7, Name: "feat-x", State: store.LaneOpen, Scope: []string{"src/**", "tests/**"}}
		case "act/runs":
			body = api.RunView{Run: store.Run{ID: 9, Agent: "claude"}, Lane: "feat-x", Repo: "app"}
		case "read/runs/9":
			body = api.RunView{Run: store.Run{ID: 9, Agent: "claude", State: store.RunRunning}, Lane: "feat-x", Repo: "app"}
		default:
			js(403, api.Error{Error: "this worker does not serve " + path})
			return
		}
		b, _ := json.Marshal(body)
		js(200, api.WorkerRead{Worker: name, Online: true, Status: 200, Body: b})
	default:
		js(404, api.Error{Error: "not here: " + p})
	}
}

func (f *fakeController) took(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// deskOn is an env whose commands call the fake controller, as the desk's tools do.
func deskOn(t *testing.T, f *fakeController) Env {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	l := paths.Layout{Home: home}
	rt, _ := json.Marshal(api.Runtime{Addr: strings.TrimPrefix(srv.URL, "http://"), Token: "t"})
	if err := os.WriteFile(l.Runtime(), rt, 0o600); err != nil {
		t.Fatal(err)
	}
	return Env{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard, Layout: l, Cwd: home, selected: true}
}

func deskTool(t *testing.T, env Env, name string, a map[string]any) (string, bool) {
	t.Helper()
	for _, tl := range mcpTools() {
		if tl.Name == name {
			res := callTool(context.Background(), env, tl, a, 0)
			return res["content"].([]map[string]any)[0]["text"].(string), res["isError"].(bool)
		}
	}
	t.Fatalf("no tool %s", name)
	return "", false
}

// On a controller, the desk's lane_open and lane_run name the repo by its origin and go
// to the worker that holds it: the lane opens there with the worker's ids, and the run
// starts there, each answer saying which worker.
func TestDeskToolsGoToTheRepoWorker(t *testing.T) {
	f := &fakeController{t: t, role: api.RoleController, holders: []string{"work"}}
	env := deskOn(t, f)
	text, isErr := deskTool(t, env, "lane_open", map[string]any{"repo": "gitlab.example.com/g/app", "name": "review", "scope": []any{"docs/**"}})
	if isErr || !strings.Contains(text, "on worker work, repo app (gitlab.example.com/g/app)") || !strings.Contains(text, "opened lane review (id 4) in app") {
		t.Fatalf("lane_open on a controller: %v %s", isErr, text)
	}
	if acts := f.took("POST " + api.PathClusterWorkers + "/work/act/lanes"); len(acts) != 1 {
		t.Fatalf("the lane was not opened on work: %v", f.calls)
	}
	var open api.OpenLaneBody
	json.Unmarshal([]byte(f.bodies["POST "+api.PathClusterWorkers+"/work/act/lanes"]), &open)
	if open.RepoID != 7 || open.Name != "review" {
		t.Fatalf("the open did not use the worker's repo: %+v", open)
	}
	if routes := f.took("GET " + api.PathClusterRoute); len(routes) != 1 || !strings.Contains(routes[0], "origin=gitlab.example.com") {
		t.Fatalf("the route was not asked by the repo: %v", routes)
	}

	text, isErr = deskTool(t, env, "lane_run", map[string]any{"repo": "app", "lane": "feat-x", "agent": "claude", "task": "look for bugs"})
	if isErr || !strings.Contains(text, "on worker work") || !strings.Contains(text, "started run 9") {
		t.Fatalf("lane_run on a controller: %v %s", isErr, text)
	}
	var start dispatch.StartRequest
	json.Unmarshal([]byte(f.bodies["POST "+api.PathClusterWorkers+"/work/act/runs"]), &start)
	if start.LaneID != 3 || start.Prompt != "look for bugs" {
		t.Fatalf("the run did not start in the worker's lane: %+v", start)
	}
	if routes := f.took("GET " + api.PathClusterRoute); !strings.Contains(routes[len(routes)-1], "lane=feat-x") {
		t.Fatalf("lane_run did not route by its lane: %v", routes)
	}

	// A run's id is the worker's: the desk names the worker.
	if text, isErr := deskTool(t, env, "run_status", map[string]any{"id": float64(9), "worker": "work"}); !strings.Contains(text, "on worker work") || len(f.took("GET "+api.PathClusterWorkers+"/work/read/runs/9")) == 0 {
		t.Fatalf("run_status on a worker: %v %s", isErr, text)
	}
	// A lane the controller has not stored: a read looks by the repo alone; an action
	// never guesses the lane's worker.
	if text, isErr := deskTool(t, env, "lane_close", map[string]any{"repo": "app", "name": "unstored"}); !isErr || !strings.Contains(text, "no worker in this tenant has lane unstored") {
		t.Fatalf("lane_close of an unstored lane: %v %s", isErr, text)
	}
	if acts := f.took("POST " + api.PathClusterWorkers + "/work/act/lanes/"); len(acts) != 0 {
		t.Fatalf("an unstored lane was acted on: %v", acts)
	}
	before := len(f.took("GET " + api.PathClusterRoute))
	deskTool(t, env, "repo_files", map[string]any{"repo": "app", "lane": "unstored"})
	if routes := f.took("GET " + api.PathClusterRoute); len(routes) != before+2 || strings.Contains(routes[len(routes)-1], "lane=") {
		t.Fatalf("a read of an unstored lane did not route by the repo: %v", routes[before:])
	}
	// Nothing ran on the controller's own lanes or runs.
	if own := append(f.took("POST "+api.PathLanes), f.took("POST "+api.PathRuns)...); len(own) != 0 {
		t.Fatalf("the controller was asked to act itself: %v", own)
	}
}

// A repo on two workers goes where the controller's route says, and the answer names the
// worker and the other one; naming the worker sends it there. Another tenant's worker is
// refused as no worker.
func TestDeskToolsNameTheWorker(t *testing.T) {
	f := &fakeController{t: t, role: api.RoleController, holders: []string{"home", "work"}, tenant: "theirs"}
	env := deskOn(t, f)
	args := map[string]any{"repo": "app", "name": "review", "scope": []any{"docs/**"}}
	text, isErr := deskTool(t, env, "lane_open", args)
	if isErr || !strings.Contains(text, "on worker home") || !strings.Contains(text, "primary worker") || !strings.Contains(text, "also on work (pass worker to use another)") {
		t.Fatalf("a repo on two workers: %v %s", isErr, text)
	}
	if acts := f.took("POST " + api.PathClusterWorkers + "/home/act/lanes"); len(acts) != 1 {
		t.Fatalf("the open did not go to the route's worker: %v", f.calls)
	}
	args["worker"] = "work"
	if text, isErr := deskTool(t, env, "lane_open", args); isErr || !strings.Contains(text, "on worker work") || !strings.Contains(text, "the worker named") {
		t.Fatalf("with the worker named: %v %s", isErr, text)
	}
	if routes := f.took("GET " + api.PathClusterRoute); !strings.Contains(routes[len(routes)-1], "worker=work") {
		t.Fatalf("the worker named was not pinned: %v", routes)
	}
	if text, isErr := deskTool(t, env, "run_status", map[string]any{"id": float64(9), "worker": "theirs"}); !isErr || !strings.Contains(text, "no worker theirs") {
		t.Fatalf("another tenant's worker: %v %s", isErr, text)
	}
	if text, isErr := deskTool(t, env, "repo_files", map[string]any{"repo": "nothing"}); !isErr || !strings.Contains(text, "no online worker in this tenant has nothing") {
		t.Fatalf("a repo no worker has: %v %s", isErr, text)
	}
}

// On a daemon that is no controller, the tools run where they are, and a worker argument
// is refused with why.
func TestDeskToolsStayLocalOffAController(t *testing.T) {
	f := &fakeController{t: t, role: api.RoleAlone, holders: []string{"work"}}
	env := deskOn(t, f)
	tl := mcpTools()
	var open mcpTool
	for _, x := range tl {
		if x.Name == "lane_open" {
			open = x
		}
	}
	renv, a, note, err := routeTool(context.Background(), env, open, map[string]any{"repo": "app"})
	if err != nil || renv.Worker != "" || note != "" || a["repo"] != "app" {
		t.Fatalf("a local daemon routed: %+v %v %q %v", renv.Worker, a, note, err)
	}
	if text, isErr := deskTool(t, env, "run_status", map[string]any{"id": float64(9), "worker": "work"}); !isErr || !strings.Contains(text, "not a controller") {
		t.Fatalf("worker on a local daemon: %v %s", isErr, text)
	}
	if len(f.took("GET "+api.PathClusterRoute)) != 0 {
		t.Fatal("a local daemon was asked for a route")
	}
}

// Every routed tool takes worker; no other tool does.
func TestRoutedToolsTakeWorker(t *testing.T) {
	seen := map[string]bool{}
	for _, tl := range mcpTools() {
		_, has := tl.InputSchema["properties"].(map[string]any)["worker"]
		_, routed := toolRoutes[tl.Name]
		if has != routed || (tl.route != nil) != routed {
			t.Errorf("%s: worker %v, routed %v", tl.Name, has, routed)
		}
		seen[tl.Name] = true
	}
	for name := range toolRoutes {
		if !seen[name] {
			t.Errorf("toolRoutes names %s, which is no tool", name)
		}
	}
}

// On a controller, the desk's lane_narrow and lane_widen go to the lane's own worker, with
// the worker's lane id, and the answer names the worker; the controller rescopes nothing
// of its own.
func TestDeskScopeToolsGoToTheLaneWorker(t *testing.T) {
	f := &fakeController{t: t, role: api.RoleController, holders: []string{"home", "work"}}
	env := deskOn(t, f)
	text, isErr := deskTool(t, env, "lane_narrow", map[string]any{"repo": "app", "name": "feat-x", "drop": []any{"src/**"}, "to": []any{"src/a/**"}, "worker": "work"})
	if isErr || !strings.Contains(text, "on worker work") || !strings.Contains(text, "lane feat-x scope narrowed: src/a/**") {
		t.Fatalf("lane_narrow on a controller: %v %s", isErr, text)
	}
	var narrow api.NarrowLane
	json.Unmarshal([]byte(f.bodies["POST "+api.PathClusterWorkers+"/work/act/lanes/3/narrow"]), &narrow)
	if strings.Join(narrow.Drop, ",") != "src/**" || strings.Join(narrow.To, ",") != "src/a/**" {
		t.Fatalf("the narrow did not reach the worker's lane: %+v (%v)", narrow, f.calls)
	}
	text, isErr = deskTool(t, env, "lane_widen", map[string]any{"repo": "app", "name": "feat-x", "add": []any{"tests/**"}, "decision": float64(5)})
	if isErr || !strings.Contains(text, "on worker home") || !strings.Contains(text, "lane feat-x scope: src/**, tests/**") {
		t.Fatalf("lane_widen on a controller: %v %s", isErr, text)
	}
	var widen api.WidenLane
	json.Unmarshal([]byte(f.bodies["POST "+api.PathClusterWorkers+"/home/act/lanes/3/widen"]), &widen)
	if strings.Join(widen.Add, ",") != "tests/**" || widen.Decision != 5 {
		t.Fatalf("the widen did not reach the worker's lane: %+v (%v)", widen, f.calls)
	}
	if routes := f.took("GET " + api.PathClusterRoute); len(routes) != 2 || !strings.Contains(routes[0], "lane=feat-x") || !strings.Contains(routes[1], "lane=feat-x") {
		t.Fatalf("the scope tools did not route by their lane: %v", routes)
	}
	if own := f.took("POST " + api.PathLanes); len(own) != 0 {
		t.Fatalf("the controller was asked to rescope itself: %v", own)
	}
	// An unstored lane is never guessed at: an action needs the lane's own worker.
	if text, isErr := deskTool(t, env, "lane_narrow", map[string]any{"repo": "app", "name": "unstored", "drop": []any{"x"}}); !isErr || !strings.Contains(text, "no worker in this tenant has lane unstored") {
		t.Fatalf("lane_narrow of an unstored lane: %v %s", isErr, text)
	}
}
