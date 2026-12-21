package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/client"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/crook"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/paths"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/store/sqlite"
)

// appOrigin is the origin every acting worker's repo reports.
const appOrigin = "git@gitlab.example.com:g/app.git"

// promptAgent is a fake agent (as cursor): it names a session when asked, and writes each
// prompt it is given to $PROMPTS.
const promptAgent = `#!/bin/sh
if [ "$1" = create-chat ]; then echo "11111111-2222-4333-8444-555555555555"; exit 0; fi
{ cat; echo; echo "--"; } >> "$PROMPTS"
echo "did it"
exit 0
`

// actingWorker is a worker with a real repo (a clone of a bare origin) whose agent is
// promptAgent, and the file its prompts go to.
type actingWorker struct {
	*node
	repo    int64
	prompts string
}

func newActingWorker(t *testing.T, h *controllerRig, wrap func(*sqlite.DB) store.Store) *actingWorker {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake agent is a shell script")
	}
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@e", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@e"} {
		t.Setenv(k, v)
	}
	m := h.workerWith(t, "", wrap)
	root, _ := paths.Canonical(t.TempDir())
	g := func(dir string, args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	origin := filepath.Join(root, "origin.git")
	g(root, "init", "-q", "--bare", origin)
	ws := filepath.Join(root, "ws")
	app := filepath.Join(ws, "app")
	g(root, "clone", "-q", origin, app)
	os.WriteFile(filepath.Join(app, "README.md"), []byte("hi\n"), 0o644)
	g(app, "add", ".")
	g(app, "commit", "-q", "-m", "init")
	g(app, "push", "-q", "origin", "HEAD:main")
	w, err := m.st.SaveWorkspace(context.Background(), store.Workspace{Name: "ws", Path: ws}, []store.Repo{{Name: "app", Path: app, Remote: appOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	repos, _ := m.st.Repos(context.Background(), w.ID)
	agent := filepath.Join(root, "agent")
	os.WriteFile(agent, []byte(promptAgent), 0o755)
	prompts := filepath.Join(root, "prompts")
	t.Setenv("PROMPTS", prompts)
	m.s.Runner = &dispatch.Runner{Store: m.st, Config: config.Default(), Dir: filepath.Join(root, "runs"), Log: m.s.Log}
	dispatch.SetLookPath(m.s.Runner, func(string) (string, error) { return agent, nil })
	host := strings.TrimPrefix(m.loop.URL, "http://")
	m.s.addr.Store(&host)
	m.s.Runner.SetCredentials(m.s)
	t.Cleanup(m.s.Runner.Wait)
	return &actingWorker{node: m, repo: repos[0].ID, prompts: prompts}
}

// linkAs enrols the worker under name and links it.
func linkAs(t *testing.T, h *controllerRig, m *node, name string) (stop func()) {
	t.Helper()
	if got := m.join(h.addWorker(name)); got != 200 {
		t.Fatalf("join: %d", got)
	}
	stop = m.s.StartCluster(context.Background())
	t.Cleanup(stop)
	eventually(t, name+" online with actions", func() bool {
		mb, _ := workerOf(h.cluster(), name)
		return mb.Online && len(mb.Repos) > 0 && strings.Contains(strings.Join(mb.Capabilities, ","), api.CapAct)
	})
	return stop
}

// deskFor is a desk token on the controller for a turn the person (the user named; olive,
// an owner of the default tenant, is made when first asked for) started, or one Shepherd started when human is false.
func (h *controllerRig) deskFor(t *testing.T, user string, human bool) string {
	t.Helper()
	u, err := h.s.users().UserByAlias(context.Background(), auth.AliasLocal, user)
	if err != nil && user == "olive" {
		u, err = h.s.users().AddUser(context.Background(), "olive", "default", auth.RoleOwner, time.Now())
	}
	if err != nil {
		t.Fatal(err)
	}
	tok, err := h.s.MintDeskTurn(desk.TokenFor{Human: human, Session: "s", User: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// act is an action through the controller with the token (the operator's when ""), and
// an idempotency key when key is not "".
func (h *controllerRig) act(tok, tenant, worker, path string, body any, key string) (int, api.WorkerRead, string) {
	h.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", h.loop.URL+api.PathClusterWorkers+"/"+worker+api.WorkerActSuffix+strings.TrimPrefix(path, "/v1/"), bytes.NewReader(b))
	if tok == "" {
		tok = h.s.Token
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	if tenant != "" {
		req.Header.Set(api.TenantHeader, tenant)
	}
	if key != "" {
		req.Header.Set(api.IdempotencyHeader, key)
	}
	resp, err := readClient.Do(req)
	if err != nil {
		h.t.Error(err)
		return 0, api.WorkerRead{}, err.Error()
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out api.WorkerRead
	json.Unmarshal(raw, &out)
	return resp.StatusCode, out, string(raw)
}

// openLane opens a lane on the worker through the controller.
func (h *controllerRig) openLane(t *testing.T, tok string, w *actingWorker) int64 {
	t.Helper()
	return h.openNamed(t, tok, w, "feat-x", "src/**")
}

// openNamed opens the lane named, with the scope, on the worker through the controller.
func (h *controllerRig) openNamed(t *testing.T, tok string, w *actingWorker, name, scope string) int64 {
	t.Helper()
	code, got, raw := h.act(tok, "", "work", api.PathLanes, fold.OpenRequest{RepoID: w.repo, Name: name, Scope: []string{scope}}, "")
	var l fold.Opened
	json.Unmarshal(got.Body, &l)
	if code != 200 || l.ID == 0 {
		t.Fatalf("open lane %s through the link: %d %s", name, code, raw)
	}
	return l.ID
}

// runDone waits for a worker's run to end, read through the controller.
func (h *controllerRig) runDone(t *testing.T, id int64) api.RunView {
	t.Helper()
	var v api.RunView
	eventually(t, fmt.Sprintf("run %d done", id), func() bool {
		_, got, _ := h.read("", "work", fmt.Sprintf("%s/%d", api.PathRuns, id))
		json.Unmarshal(got.Body, &v)
		return v.ID == id && v.State != store.RunRunning && v.State != ""
	})
	return v
}

// A run started at the controller runs on the worker, as the person who asked; its outcome
// reads through the link; a decision answered at the controller reaches the asking run;
// and the controller starts no agent of its own for the worker's repo.
func TestActionsThroughTheLinkRunOnTheWorker(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	tok := h.deskFor(t, "olive", true)
	// Crook has one recorder for the process: the worker's, so its verdicts are in its store.
	crook.SetRecorder(syncCrook{&crookRecorder{st: w.s.Store}}, nil)

	lane := h.openLane(t, tok, w)
	code, got, raw := h.act(tok, "", "work", api.PathRuns, dispatch.StartRequest{LaneID: lane, Agent: "cursor", Prompt: "write the thing"}, "")
	var rv api.RunView
	json.Unmarshal(got.Body, &rv)
	if code != 200 || rv.ID == 0 || rv.Lane != "feat-x" {
		t.Fatalf("start a run through the link: %d %s", code, raw)
	}
	done := h.runDone(t, rv.ID)
	if done.State != store.RunSucceeded {
		t.Fatalf("the run on the worker: %+v", done)
	}
	if b, _ := os.ReadFile(w.prompts); !strings.Contains(string(b), "write the thing") {
		t.Fatalf("the worker's agent never got the task: %q", b)
	}
	// The worker's own view is the controller's, and Crook there names the person.
	if _, own := w.own(fmt.Sprintf("%s/%d", api.PathRuns, rv.ID)); own.(map[string]any)["state"] != string(store.RunSucceeded) {
		t.Fatalf("the worker's own view: %v", own)
	}
	vs, _ := w.st.CrookVerdicts(context.Background(), store.CrookFilter{Limit: 200})
	found := false
	for _, v := range vs {
		if v.Action == "run.start" && strings.Contains(v.Facts, `"controller_user":"olive"`) && v.Actor == "person" && v.User == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("Crook on the worker did not record the person who started the run: %+v", vs)
	}

	// The CLI's client, told the worker (--worker), reads it as if it asked the worker.
	c := client.New(h.loop.URL, h.s.Token)
	c.Worker = "work"
	c.SetScope("ws", "app")
	res, err := c.Resolve(context.Background(), client.RemoteCwd)
	if err != nil || res.Repo == nil || res.Repo.ID != w.repo {
		t.Fatalf("resolve through the worker: %+v %v", res, err)
	}
	if lanes, err := c.Lanes(context.Background(), res.Workspace.ID, w.repo); err != nil || len(lanes) != 1 || lanes[0].ID != lane {
		t.Fatalf("lanes through the worker: %+v %v", lanes, err)
	}
	if run, err := c.Run(context.Background(), rv.ID); err != nil || run.State != store.RunSucceeded {
		t.Fatalf("the run through the worker: %+v %v", run, err)
	}
	if lg, err := c.RunLog(context.Background(), rv.ID, 0); err != nil || !strings.Contains(lg.Data, "did it") {
		t.Fatalf("the run's log through the worker: %+v %v", lg, err)
	}
	if _, err := c.Cluster(context.Background()); err != nil {
		t.Fatalf("a cluster call is the controller's own, not the worker's: %v", err)
	}

	// The agent asks; the person answers at the controller; the answer reaches the run.
	d, err := w.st.CreateDecision(context.Background(), store.Decision{RunID: rv.ID, Question: "which colour", Options: []string{"blue", "red"}})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, raw := h.act(h.deskFor(t, "olive", false), "", "work", fmt.Sprintf("%s/%d/answer", api.PathDecisions, d.ID), api.Answer{Answer: "blue"}, ""); code != http.StatusForbidden {
		t.Fatalf("the desk answered on its own: %d %s", code, raw)
	}
	if code, _, raw := h.act(tok, "", "work", fmt.Sprintf("%s/%d/answer", api.PathDecisions, d.ID), api.Answer{Answer: "blue"}, ""); code != 200 {
		t.Fatalf("answer through the link: %d %s", code, raw)
	}
	eventually(t, "the answer delivered to the asking run", func() bool {
		b, _ := os.ReadFile(w.prompts)
		cur, _ := w.st.Decision(context.Background(), d.ID)
		return strings.Contains(string(b), "blue") && cur.AnswerRun != 0
	})

	// A controller with a lane in the same repo does not start an agent for it.
	h.s.Runner = &dispatch.Runner{Store: h.st, Config: config.Default(), Dir: filepath.Join(h.home, "runs"), Log: h.s.Log}
	ws, _ := h.st.SaveWorkspace(context.Background(), store.Workspace{Name: "here", Path: h.home + "/here"}, []store.Repo{{Name: "app", Path: h.home + "/here/app", Remote: "https://gitlab.example.com/g/app"}})
	repos, _ := h.st.Repos(context.Background(), ws.ID)
	l, _ := h.st.CreateLane(context.Background(), store.Lane{RepoID: repos[0].ID, Name: "local", Branch: "local", Worktree: h.home + "/wt", State: store.LaneOpen, Scope: []string{"a/**"}})
	b, _ := json.Marshal(dispatch.StartRequest{LaneID: l.ID, Agent: "cursor", Prompt: "x"})
	req, _ := http.NewRequest("POST", h.loop.URL+api.PathRuns, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+h.s.Token)
	resp, err := readClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	local, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(local), "served by worker work") {
		t.Fatalf("a local start in a worker's repo: %d %s", resp.StatusCode, local)
	}
}

// A repeated action with the same key is done once and answered with the first answer; a
// key reused for another action is refused.
func TestRepeatedKeyActsOnce(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	lane := h.openLane(t, "", w)
	start := dispatch.StartRequest{LaneID: lane, Agent: "cursor", Prompt: "once"}
	c1, a1, raw1 := h.act("", "", "work", api.PathRuns, start, "start-1")
	c2, a2, raw2 := h.act("", "", "work", api.PathRuns, start, "start-1")
	if c1 != 200 || c2 != 200 || string(a1.Body) != string(a2.Body) {
		t.Fatalf("the same key twice:\n %d %s\n %d %s", c1, raw1, c2, raw2)
	}
	var rv api.RunView
	json.Unmarshal(a1.Body, &rv)
	h.runDone(t, rv.ID)
	if runs, _ := w.st.Runs(context.Background(), lane, "", 100); len(runs) != 1 {
		t.Fatalf("%d runs for one key", len(runs))
	}
	if b, _ := os.ReadFile(w.prompts); strings.Count(string(b), "once") != 1 {
		t.Fatalf("the agent was started %d times: %q", strings.Count(string(b), "once"), b)
	}
	start.Prompt = "another"
	if code, got, raw := h.act("", "", "work", api.PathRuns, start, "start-1"); code != http.StatusConflict || !strings.Contains(got.Error, "another action") {
		t.Fatalf("a key reused for another action: %d %s", code, raw)
	}
	// Without a key, each action is its own, and the answer says which key it was given.
	_, a3, _ := h.act("", "", "work", api.PathRuns, dispatch.StartRequest{LaneID: lane, Agent: "cursor", Prompt: "third"}, "")
	json.Unmarshal(a3.Body, &rv)
	h.runDone(t, rv.ID)
	if runs, _ := w.st.Runs(context.Background(), lane, "", 100); len(runs) != 2 {
		t.Fatalf("%d runs after a keyless action", len(runs))
	}
}

// A lane opened through the controller is shipped and closed there too: each is the
// worker's own action, taken as the person, once per key, and Crook on the worker names
// the person who shipped.
func TestLaneCloseAndShipThroughTheLink(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	crook.SetRecorder(syncCrook{&crookRecorder{st: w.s.Store}}, nil)
	tok := h.deskFor(t, "olive", true)
	lane := h.openLane(t, tok, w)

	// Ship is the worker's own: its rules refuse a repo that has not opted in to
	// Shepherd pushing, with the worker's answer, not the link's 403.
	ship := fmt.Sprintf("%s/%d/ship", api.PathLanes, lane)
	code, got, raw := h.act(tok, "", "work", ship, map[string]any{}, "ship-1")
	if code != http.StatusConflict || !got.Online || strings.Contains(got.Error, "does not serve") || !strings.Contains(got.Error, "feat-x") {
		t.Fatalf("ship through the link: %d %s", code, raw)
	}
	if again, got2, _ := h.act(tok, "", "work", ship, map[string]any{}, "ship-1"); again != code || string(got2.Body) != string(got.Body) {
		t.Fatalf("the same ship key twice: %d %s", again, got2.Body)
	}

	// Close: the lane and its worktree go on the worker, once for one key.
	l, _ := w.st.Lane(context.Background(), lane)
	closePath := fmt.Sprintf("%s/%d/close", api.PathLanes, lane)
	c1, a1, raw1 := h.act(tok, "", "work", closePath, api.CloseLane{Force: true}, "close-1")
	var res fold.CloseResult
	json.Unmarshal(a1.Body, &res)
	if c1 != 200 || res.Lane.ID != lane || res.Lane.State != store.LaneClosed {
		t.Fatalf("close through the link: %d %s", c1, raw1)
	}
	if cur, _ := w.st.Lane(context.Background(), lane); cur.State != store.LaneClosed {
		t.Fatalf("the worker's lane after a close through the link: %+v", cur)
	}
	if _, err := os.Stat(l.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the worktree is still there: %v", err)
	}
	if c2, a2, raw2 := h.act(tok, "", "work", closePath, api.CloseLane{Force: true}, "close-1"); c2 != 200 || string(a2.Body) != string(a1.Body) {
		t.Fatalf("the same close key twice: %d %s", c2, raw2)
	}
	// A new key is a new close, which the worker refuses: the lane is closed already.
	if c3, _, raw3 := h.act(tok, "", "work", closePath, api.CloseLane{Force: true}, "close-2"); c3 == 200 {
		t.Fatalf("a second close of a closed lane: %d %s", c3, raw3)
	}
	vs, _ := w.st.CrookVerdicts(context.Background(), store.CrookFilter{Limit: 200})
	found := false
	for _, v := range vs {
		if strings.Contains(v.Facts, `"controller_user":"olive"`) && v.Action == "lane.ship" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Crook on the worker did not record the person who shipped the lane: %+v", vs)
	}

	// The CLI's client, told the worker (--worker), ships and closes as the CLI does.
	other := h.openNamed(t, tok, w, "feat-z", "lib/**")
	c := client.New(h.loop.URL, h.s.Token)
	c.Worker = "work"
	if _, err := c.ShipLane(context.Background(), other); err == nil || !strings.Contains(err.Error(), "feat-z") {
		t.Fatalf("ship through the worker's client: %v", err)
	}
	if r, err := c.CloseLane(context.Background(), other, true); err != nil || r.Lane.Name != "feat-z" {
		t.Fatalf("close through the worker's client: %+v %v", r, err)
	}
}

// A lane's scope is changed on its worker through the link: the desk narrows it in any
// turn, and widens it only in a turn the person started, citing their answered decision
// from the lane's own runs, as on the worker's own desk. The operator's free rescope is
// still not served (TestActionsRefused).
func TestLaneScopeThroughTheLink(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	ctx := context.Background()
	person := h.deskFor(t, "olive", true)
	system := h.deskFor(t, "olive", false)
	lane := h.openNamed(t, person, w, "feat-s", "src/**")
	scope := func() string {
		l, _ := w.st.Lane(ctx, lane)
		return strings.Join(l.Scope, ",")
	}

	code, got, raw := h.act(system, "", "work", api.PathLaneNarrow(lane), api.NarrowLane{Drop: []string{"src/**"}, To: []string{"src/a/**", "src/b/**"}}, "")
	var l store.Lane
	json.Unmarshal(got.Body, &l)
	if code != 200 || strings.Join(l.Scope, ",") != "src/a/**,src/b/**" || scope() != "src/a/**,src/b/**" {
		t.Fatalf("narrow through the link: %d %s (worker has %s)", code, raw, scope())
	}
	if code, got, raw := h.act(system, "", "work", api.PathLaneNarrow(lane), api.NarrowLane{To: []string{"lib/**"}}, ""); code != http.StatusBadRequest || !strings.Contains(got.Error, "feat-s") {
		t.Fatalf("a narrow that takes new ground: %d %s", code, raw)
	}

	run, err := w.st.CreateRun(ctx, store.Run{LaneID: lane, Agent: "claude", Prompt: "x", State: store.RunSucceeded})
	if err != nil {
		t.Fatal(err)
	}
	d, err := w.st.CreateDecision(ctx, store.Decision{RunID: run.ID, Question: "may I add tests?", State: store.DecisionOpen})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.AnswerDecision(ctx, d.ID, "yes"); err != nil {
		t.Fatal(err)
	}
	widen := api.WidenLane{Add: []string{"tests/**"}, Decision: d.ID}
	if code, _, raw := h.act(system, "", "work", api.PathLaneWiden(lane), widen, ""); code != http.StatusForbidden {
		t.Fatalf("a widen in a turn Shepherd started: %d %s", code, raw)
	}
	if code, _, raw := h.act(person, "", "work", api.PathLaneWiden(lane), api.WidenLane{Add: []string{"tests/**"}}, ""); code != http.StatusBadRequest {
		t.Fatalf("a widen with no decision: %d %s", code, raw)
	}
	if scope() != "src/a/**,src/b/**" {
		t.Fatalf("a refused widen changed the scope: %s", scope())
	}
	code, got, raw = h.act(person, "", "work", api.PathLaneWiden(lane), widen, "")
	json.Unmarshal(got.Body, &l)
	if code != 200 || strings.Join(l.Scope, ",") != "src/a/**,src/b/**,tests/**" || scope() != "src/a/**,src/b/**,tests/**" {
		t.Fatalf("widen through the link: %d %s (worker has %s)", code, raw, scope())
	}
}

// The worker refuses an action off its list, and one whose role is a viewer's, whatever
// the controller sends; at the controller a viewer is refused before anything is sent,
// and an action on an offline worker is refused at once and not queued.
func TestActionsRefused(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	w := newActingWorker(t, h, nil)
	stop := linkAs(t, h, w.node, "work")
	lane := h.openLane(t, "", w)

	for _, p := range []string{fmt.Sprintf("%s/%d/scope", api.PathLanes, lane), fmt.Sprintf("%s/%d/gate", api.PathLanes, lane), api.PathRepos, api.PathWorkspaces, fmt.Sprintf("%s/%d/fix", api.PathRuns, 1)} {
		code, got, raw := h.act("", "", "work", p, map[string]any{"add": []string{"**"}}, "")
		if code != http.StatusForbidden || !got.Online || !strings.Contains(got.Error, "this worker does not serve POST "+p) {
			t.Errorf("%s through the controller: %d %s", p, code, raw)
		}
	}
	if l, _ := w.st.Lane(context.Background(), lane); l.State != store.LaneOpen || len(l.Scope) != 1 {
		t.Fatalf("a refused action changed the lane: %+v", l)
	}
	// A viewer's close or ship, sent to the worker raw, is refused there.
	for _, p := range []string{fmt.Sprintf("%s/%d/close", api.PathLanes, lane), fmt.Sprintf("%s/%d/ship", api.PathLanes, lane)} {
		reply, _ := w.s.serveCall(context.Background(), api.LinkFrame{Type: api.FrameCall, CallID: "c", DeadlineMS: 5000, Key: "k-viewer-" + p, Method: "POST", Path: p, Body: json.RawMessage(`{"force":true}`), User: "victor", Role: "viewer", Actor: api.ActorPerson})
		if reply.Status != http.StatusForbidden {
			t.Fatalf("a viewer's %s at the worker: %d %s", p, reply.Status, reply.Body)
		}
	}
	if l, _ := w.st.Lane(context.Background(), lane); l.State != store.LaneOpen {
		t.Fatalf("a viewer's close closed the lane: %+v", l)
	}

	// A viewer at the controller.
	if _, err := h.s.users().AddUser(context.Background(), "victor", "default", auth.RoleViewer, time.Now()); err != nil {
		t.Fatal(err)
	}
	// The controller refuses it itself, before anything is sent: the answer is its own
	// role rule's, not a worker's.
	if code, got, raw := h.act(h.deskFor(t, "victor", true), "", "work", api.PathRuns, dispatch.StartRequest{LaneID: lane, Agent: "cursor", Prompt: "no"}, ""); code != http.StatusForbidden || got.Online || !strings.Contains(raw, "needs member") {
		t.Fatalf("a viewer's action: %d %s", code, raw)
	}
	// A call that says viewer, sent to the worker raw, is a viewer's there.
	body, _ := json.Marshal(dispatch.StartRequest{LaneID: lane, Agent: "cursor", Prompt: "no"})
	reply, _ := w.s.serveCall(context.Background(), api.LinkFrame{Type: api.FrameCall, CallID: "c", DeadlineMS: 5000, Key: "k-viewer", Method: "POST", Path: api.PathRuns, Body: body, User: "victor", Role: "viewer", Actor: api.ActorPerson})
	if reply.Status != http.StatusForbidden {
		t.Fatalf("a viewer's call at the worker: %d %s", reply.Status, reply.Body)
	}
	// A role it does not know, and no key, are refused too.
	if reply, _ := w.s.serveCall(context.Background(), api.LinkFrame{Type: api.FrameCall, CallID: "c", DeadlineMS: 5000, Key: "k-god", Method: "POST", Path: api.PathRuns, Body: body, Role: "superuser"}); reply.Status != http.StatusForbidden {
		t.Fatalf("an unknown role at the worker: %d %s", reply.Status, reply.Body)
	}
	if reply, _ := w.s.serveCall(context.Background(), api.LinkFrame{Type: api.FrameCall, CallID: "c", DeadlineMS: 5000, Method: "POST", Path: api.PathRuns, Body: body}); reply.Status != http.StatusBadRequest {
		t.Fatalf("an action with no key: %d %s", reply.Status, reply.Body)
	}
	if runs, _ := w.st.Runs(context.Background(), lane, "", 100); len(runs) != 0 {
		t.Fatalf("a refused action started %d runs", len(runs))
	}

	// Offline: refused at once, and nothing happens when the worker is back.
	stop()
	eventually(t, "offline", func() bool { mb, _ := workerOf(h.cluster(), "work"); return !mb.Online })
	began := time.Now()
	code, got, raw := h.act("", "", "work", api.PathRuns, dispatch.StartRequest{LaneID: lane, Agent: "cursor", Prompt: "later"}, "")
	if took := time.Since(began); took > time.Second {
		t.Fatalf("an offline action took %v", took)
	}
	if code != http.StatusServiceUnavailable || !strings.Contains(got.Error, "offline since") || !strings.Contains(got.Error, "not queued") {
		t.Fatalf("an offline action: %d %s", code, raw)
	}
	restart := w.s.StartCluster(context.Background())
	defer restart()
	eventually(t, "online again", func() bool { mb, _ := workerOf(h.cluster(), "work"); return mb.Online })
	time.Sleep(4 * linkPingEvery)
	if runs, _ := w.st.Runs(context.Background(), lane, "", 100); len(runs) != 0 {
		t.Fatalf("an offline action ran later: %d runs", len(runs))
	}
}

// Another tenant's worker answers an action as a worker that does not exist does.
func TestActionsStayInTheirTenant(t *testing.T) {
	fastLink(t)
	ts := &tenantStore{}
	ts.tenant.Store(2)
	h := newControllerRigWith(t, func(db *sqlite.DB) store.Store { ts.DB = db; return ts })
	w := newActingWorker(t, h, nil)
	linkAs(t, h, w.node, "work")
	body := fold.OpenRequest{RepoID: w.repo, Name: "feat-y", Scope: []string{"src/**"}}
	c1, _, a1 := h.act("", "", "work", api.PathLanes, body, "")
	c2, _, a2 := h.act("", "", "nobody", api.PathLanes, body, "")
	if c1 != http.StatusNotFound || c1 != c2 || strings.Replace(a1, "no worker work", "no worker nobody", 1) != a2 {
		t.Fatalf("another tenant's worker answers unlike none:\n %d %s\n %d %s", c1, a1, c2, a2)
	}
	if ls, _ := w.st.Lanes(context.Background(), w.repo); len(ls) != 0 {
		t.Fatalf("another tenant opened a lane: %+v", ls)
	}
	code, got, raw := h.act("", "acme", "work", api.PathLanes, body, "")
	if code != 200 {
		t.Fatalf("its own tenant: %d %s", code, raw)
	}
	// Its lane's scope is the tenant's to change: from another tenant, widening and
	// narrowing it are answered as for a worker that does not exist, and change nothing.
	var opened fold.Opened
	json.Unmarshal(got.Body, &opened)
	for _, c := range []struct {
		path string
		body any
	}{
		{api.PathLaneNarrow(opened.ID), api.NarrowLane{To: []string{"src/a/**"}, Drop: []string{"src/**"}}},
		{api.PathLaneWiden(opened.ID), api.WidenLane{Add: []string{"docs/**"}, Decision: 1}},
	} {
		c1, _, a1 := h.act("", "", "work", c.path, c.body, "")
		c2, _, a2 := h.act("", "", "nobody", c.path, c.body, "")
		if c1 != http.StatusNotFound || c1 != c2 || strings.Replace(a1, "no worker work", "no worker nobody", 1) != a2 {
			t.Errorf("%s from another tenant answers unlike no worker:\n %d %s\n %d %s", c.path, c1, a1, c2, a2)
		}
	}
	if l, _ := w.st.Lane(context.Background(), opened.ID); strings.Join(l.Scope, ",") != "src/**" {
		t.Fatalf("another tenant changed the lane's scope: %v", l.Scope)
	}
	if code, _, raw := h.act("", "acme", "work", api.PathLaneNarrow(opened.ID), api.NarrowLane{To: []string{"src/a/**"}, Drop: []string{"src/**"}}, ""); code != 200 {
		t.Fatalf("narrowing in its own tenant: %d %s", code, raw)
	}
	// The route does not offer another tenant's worker either.
	var e api.Error
	if code := h.call("GET", api.PathClusterRoute+"?origin="+appOrigin, nil, &e); code != http.StatusNotFound {
		t.Fatalf("a route to another tenant's worker: %d", code)
	}
	req, _ := http.NewRequest("GET", h.loop.URL+api.PathClusterRoute+"?origin="+appOrigin, nil)
	req.Header.Set("Authorization", "Bearer "+h.s.Token)
	req.Header.Set(api.TenantHeader, "acme")
	if resp, err := readClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("the route in its own tenant: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}
}

// A worker from before actions is reported as not taking them, and sent nothing.
func TestOlderWorkerDoesNotTakeActions(t *testing.T) {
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
	conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","daemon_id":"`+m.s.DaemonID()+`","version":"0.9.1","api_level":1,"capabilities":["status","repos","read"]}`))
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
	code, got, raw := h.act("", "", "work", api.PathRuns, map[string]any{"lane_id": 1}, "")
	if code != http.StatusNotImplemented || !got.Unsupported || !strings.Contains(got.Note, "0.9.1") {
		t.Fatalf("an action on an old worker: %d %s", code, raw)
	}
	select {
	case fr := <-calls:
		t.Fatalf("the old worker was sent a call: %+v", fr)
	default:
	}
}

// Which worker serves a repo: the caller's own first, then any online worker with the
// repo and the agent; a lane's own worker when it has one.
func TestRouteChoosesAWorker(t *testing.T) {
	fastLink(t)
	h := newControllerRig(t)
	alpha := h.worker(t, "")
	alpha.saveRepos("ws", store.Repo{Name: "app", Remote: appOrigin})
	fakeAgents(alpha, "claude", "copilot")
	linkAs(t, h, alpha, "alpha")
	mine := h.worker(t, "")
	mine.saveRepos("ws", store.Repo{Name: "app", Remote: "https://gitlab.example.com/g/app"})
	fakeAgents(mine, "claude")
	// "work" is olive's own.
	owner := h.deskFor(t, "olive", true)
	var c api.WorkerCode
	if code := h.call("POST", api.PathClusterWorkers, api.WorkerAdd{Name: "work", Owner: "olive"}, &c); code != 200 {
		t.Fatalf("add with an owner: %d", code)
	}
	mine.join(c.Code)
	stop := mine.s.StartCluster(context.Background())
	t.Cleanup(stop)
	eventually(t, "work online", func() bool { mb, _ := workerOf(h.cluster(), "work"); return mb.Online && len(mb.Repos) > 0 })
	if mb, _ := workerOf(h.cluster(), "work"); mb.Owner != "olive" {
		t.Fatalf("the worker's owner: %q", mb.Owner)
	}

	route := func(tok, q string) (int, api.WorkerRoute, string) {
		req, _ := http.NewRequest("GET", h.loop.URL+api.PathClusterRoute+"?"+q, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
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
	o := "origin=" + appOrigin
	if code, got, raw := route(owner, o); code != 200 || got.Worker != "work" || got.Why != "your own worker" || len(got.Others) != 1 {
		t.Fatalf("the owner's route: %d %s", code, raw)
	}
	if code, got, raw := route(h.s.Token, o); code != 200 || got.Worker != "alpha" {
		t.Fatalf("the operator's route: %d %s", code, raw)
	}
	if code, got, raw := route(owner, o+"&agent=copilot"); code != 200 || got.Worker != "alpha" {
		t.Fatalf("the route for an agent only alpha has: %d %s", code, raw)
	}
	if code, got, raw := route(owner, o+"&worker=alpha"); code != 200 || got.Worker != "alpha" || got.Why != "the lane's own worker" {
		t.Fatalf("a lane's own worker: %d %s", code, raw)
	}
	if code, _, raw := route(owner, o+"&agent=opencode"); code != http.StatusNotFound || !strings.Contains(raw, "opencode") {
		t.Fatalf("an agent no worker has: %d %s", code, raw)
	}
	if code, _, raw := route(owner, "origin=github.com/o/other"); code != http.StatusNotFound {
		t.Fatalf("a repo no worker has: %d %s", code, raw)
	}
	stop()
	eventually(t, "work offline", func() bool { mb, _ := workerOf(h.cluster(), "work"); return !mb.Online })
	if code, _, raw := route(owner, o+"&worker=work"); code != http.StatusConflict || !strings.Contains(raw, "stays on the worker") {
		t.Fatalf("an offline lane worker: %d %s", code, raw)
	}
	if code, got, _ := route(owner, o); code != 200 || got.Worker != "alpha" {
		t.Fatalf("with the owner's own offline: %d %+v", code, got)
	}
}

// actCall is a raw action call to a worker, as its controller sends one.
func actCall(key string) api.LinkFrame {
	return api.LinkFrame{Type: api.FrameCall, CallID: "c-" + key, DeadlineMS: 5000, Key: key, Method: "POST", Path: api.PathRequests + "/7/close", Body: json.RawMessage(`{}`), User: "olive", Actor: api.ActorPerson}
}

// swapAPI puts h in place of the worker's API until the test ends, and counts the
// requests that reach it.
func swapAPI(t *testing.T, n *node, h http.HandlerFunc) *atomic.Int32 {
	t.Helper()
	var hits atomic.Int32
	old := n.s.apiHandler.Load()
	var hh http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); h(w, r) })
	n.s.apiHandler.Store(&hh)
	t.Cleanup(func() { n.s.apiHandler.Store(old) })
	return &hits
}

// What a key keeps: a failure of the link's own, before the action ran, is not kept, so
// a retry with the key runs it; an answer the handler completed is kept, a 500 included;
// a handler that ran out of time partway is kept as unknown and never run again.
func TestActKeyKeepsOnlyWhatRan(t *testing.T) {
	ctx := context.Background()
	m := newNode(t, config.Default(), "")

	// The API not up: nothing ran, and the retry runs.
	saved := m.s.apiHandler.Load()
	m.s.apiHandler.Store(nil)
	if r, _ := m.s.serveCall(ctx, actCall("k-notup")); r.Status != http.StatusServiceUnavailable {
		t.Fatalf("with no API: %d %s", r.Status, r.Body)
	}
	m.s.apiHandler.Store(saved)
	hits := swapAPI(t, m, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, map[string]int{"id": 7}) })
	if r, _ := m.s.serveCall(ctx, actCall("k-notup")); r.Status != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("the retry after a link failure: %d %s, %d runs", r.Status, r.Body, hits.Load())
	}

	// A handler's own 500 completed: kept, and not run again.
	hits = swapAPI(t, m, func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusInternalServerError, errors.New("the store broke"))
	})
	for range 2 {
		if r, _ := m.s.serveCall(ctx, actCall("k-500")); r.Status != http.StatusInternalServerError || !strings.Contains(string(r.Body), "the store broke") {
			t.Fatalf("a handler's 500: %d %s", r.Status, r.Body)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("a completed 500 ran %d times", hits.Load())
	}

	// A handler that runs out of time partway: unknown, kept, never run again.
	old := linkCallMaxWait
	linkCallMaxWait = 150 * time.Millisecond
	t.Cleanup(func() { linkCallMaxWait = old })
	hits = swapAPI(t, m, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // it did something, then hung
		writeJSON(w, http.StatusOK, map[string]int{"id": 7})
	})
	// serveAct itself, so the call's own deadline (capped at linkCallMaxWait as well) does
	// not end the wait first: the controller's is far longer than this test's cap.
	for range 2 {
		r, _ := m.s.serveAct(ctx, actCall("k-hung"))
		if r.Status != http.StatusGatewayTimeout || !strings.Contains(string(r.Body), "unknown") || !strings.Contains(string(r.Body), "k-hung") {
			t.Fatalf("a handler that ran out of time: %d %s", r.Status, r.Body)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("an action of unknown outcome ran %d times", hits.Load())
	}
	m.s.cluster.acts.mu.Lock()
	e := m.s.cluster.acts.by["k-hung"]
	m.s.cluster.acts.mu.Unlock()
	if e == nil || !e.unknown {
		t.Fatalf("the key does not record an unknown outcome: %+v", e)
	}
}
