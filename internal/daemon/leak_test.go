package daemon

// The route-level leak suite: every route the daemon serves, listed from the router, is
// called by a member of one tenant with another tenant's ids, and must give away nothing
// of the other tenant's: no rows, no counts, no ids, no feed items.
//
// It is differential. Two daemons hold the same caller's tenant and the same victim
// tenant, seeded identically, so the victim's ids are the same in both. Each also holds a
// second copy of everything: the first daemon in a third tenant nobody is a member of,
// the second in the victim's. A route that shows any of the victim's rows, counts or ids
// answers the two daemons differently. (Both hold the same number of rows, so the ids new
// rows get are the same in both: ids come from one sequence for the deployment.) Every victim row
// also carries a secret word no request sends, so a row that leaks whole is named.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/crook"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/dispatch"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/store/sqlite"
)

// otherTenant is the second tenant; spareTenant is a third that nobody is a member of.
const otherTenant, spareTenant int64 = 2, 3

// tenantWorld is one tenant's seeded rows, as the routes name them.
type tenantWorld struct {
	tag, secret                                               string
	ws, repo, lane, run, dec, req, art, next, topic, question int64
	crook, attach                                             int64
	repoPath, laneName, group, setKey, conv, tagName, wsName  string
}

// seedWorld fills one tenant with a row of every kind a route reads. Every text a person
// or agent wrote carries w.secret.
func seedWorld(t *testing.T, st store.Store, tag string) tenantWorld {
	t.Helper()
	ctx := context.Background()
	sec := "s3cret" + tag
	w := tenantWorld{tag: tag, secret: sec, repoPath: "/ws-" + tag + "/repo", laneName: "lane-" + tag, group: "grp-" + tag,
		setKey: "key-" + tag, conv: "conv-" + tag, tagName: "v9.9." + strconv.Itoa(len(tag)), wsName: "ws-" + tag}
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("seed %s: %v", tag, err)
		}
	}
	ws, err := st.SaveWorkspace(ctx, store.Workspace{Name: w.wsName, Path: "/ws-" + tag}, []store.Repo{{Name: "repo-" + tag, Path: w.repoPath}})
	ok(err)
	w.ws = ws.ID
	repos, err := st.Repos(ctx, ws.ID)
	ok(err)
	w.repo = repos[0].ID
	l, err := st.CreateLane(ctx, store.Lane{RepoID: w.repo, Name: w.laneName, Branch: "br4nch-" + tag, Worktree: "/w0rktree-" + tag, State: store.LaneOpen, Scope: []string{"a/**"}})
	ok(err)
	w.lane = l.ID
	run, err := st.CreateRun(ctx, store.Run{LaneID: w.lane, Agent: "claude", State: store.RunFailed, Prompt: "do " + sec})
	ok(err)
	w.run = run.ID
	_, err = st.AddEvent(ctx, store.Event{RunID: w.run, Kind: "text", Text: "said " + sec})
	ok(err)
	d, err := st.CreateDecision(ctx, store.Decision{RunID: w.run, Question: "which " + sec, Options: []string{"x", "y"}})
	ok(err)
	w.dec = d.ID
	q, err := st.CreateRequest(ctx, store.Request{FromRun: w.run, Kind: "question", Lane: w.laneName, Message: "ask " + sec, State: store.RequestPending})
	ok(err)
	w.req = q.ID
	cv, err := st.AddCrookVerdict(ctx, store.CrookVerdict{Action: "lane_open", Kind: "proceed", Rule: "rule-" + sec, Lane: w.laneName, Run: w.run, At: time.Now().UTC()})
	ok(err)
	w.crook = cv.ID
	ok(st.AddFeed(ctx, "note", "feed "+sec, w.run))
	ok(st.SetSetting(ctx, w.setKey, "value-"+sec))
	_, err = st.CreateReservation(ctx, store.Reservation{RepoID: w.repo, LaneID: w.lane, Tag: w.tagName, State: store.TagReserved})
	ok(err)
	now := time.Now().UTC()
	ok(st.PutConversation(ctx, store.Conversation{ID: w.conv, Agent: "claude", RepoID: w.repo, Title: "chat " + sec, Started: now, Last: now}))
	ok(st.AddSpend(ctx, store.Spend{Day: dispatch.Today(), Source: "src-" + tag, Ref: w.run, USD: 1.25}))
	draft, err := st.SaveBriefDraft(ctx, w.group, "brief "+sec, "alice")
	ok(err)
	_, err = st.ApproveBrief(ctx, draft.ID, "bob")
	ok(err)
	n, err := st.AddNextItem(ctx, store.NextItem{Title: "next " + sec})
	ok(err)
	w.next = n.ID
	tp, err := st.AddTopic(ctx, store.Topic{Title: "topic " + sec})
	ok(err)
	w.topic = tp.ID
	_, err = st.LinkTopic(ctx, store.TopicLink{TopicID: w.topic, Kind: store.TopicLane, Ref: strconv.FormatInt(w.lane, 10)})
	ok(err)
	qs, err := st.AddQuestion(ctx, store.Question{WorkspaceID: w.ws, Text: "why " + sec})
	ok(err)
	w.question = qs.ID
	_, err = st.AddDiagnosis(ctx, store.Diagnosis{RunID: w.run, Kind: "gate", Summary: "red " + sec})
	ok(err)
	ok(st.AddUsage(ctx, store.Usage{Day: dispatch.Today(), RunID: w.run, Agent: "claude", Model: "m-" + tag, Requests: 1}))
	_, err = st.AddDeskEvent(ctx, store.DeskEvent{WorkspaceID: w.ws, Kind: store.DeskUser, Text: "hello " + sec})
	ok(err)
	at, err := st.AddAttachment(ctx, store.Attachment{WorkspaceID: w.ws, SHA: "file-" + tag, Name: "f-" + sec + ".png", Mime: "image/png", Kind: "image", Size: 3})
	ok(err)
	w.attach = at.ID
	art, _, err := st.UpsertArtifact(ctx, store.Artifact{WorkspaceID: w.ws, RepoID: w.repo, LaneID: w.lane, RunID: w.run, Path: "docs/a-" + tag + ".md", Title: "a " + sec})
	ok(err)
	w.art = art.ID
	ok(st.PutLaneForge(ctx, store.LaneForge{LaneID: w.lane, MR: 4000 + int(w.lane), MRState: "opened"}))
	// The tenant's own settings: a repo profile whose brief and gate carry the secret.
	ss := st.(store.SettingsStore)
	cur, err := ss.TenantSettings(ctx)
	ok(err)
	_, err = ss.PutTenantSettings(ctx, "repos:\n  repo-"+tag+":\n    brief: rules "+sec+"\n    gate: make "+sec+"\ngroups:\n  cfggrp-"+tag+":\n    repos: [repo-"+tag+"]\ndesk:\n  model: m-"+tag+"\n", cur.Version, "alice")
	ok(err)
	return w
}

// unusedOffset is added to a world's ids for ids no tenant has.
const unusedOffset = 900000

// unused is the world with every id moved to one no row has, its names kept.
func (w tenantWorld) unused() tenantWorld {
	for _, id := range []*int64{&w.ws, &w.repo, &w.lane, &w.run, &w.dec, &w.req, &w.art, &w.next, &w.topic, &w.question, &w.crook, &w.attach} {
		*id += unusedOffset
	}
	return w
}

// asVictim is an answer to a call with the unused world's ids, written with the victim's
// ids, to compare with the answer to the same call with the victim's.
func (w tenantWorld) asVictim(answer string, vic tenantWorld) string {
	return regexp.MustCompile(`\b9\d{5}\b`).ReplaceAllStringFunc(answer, func(n string) string {
		id, _ := strconv.ParseInt(n, 10, 64)
		return strconv.FormatInt(id-unusedOffset, 10)
	})
}

// words are what names the world's rows that no request of the suite sends, so an answer
// that holds one shows a row.
func (w tenantWorld) words() []string {
	return []string{w.secret, "br4nch-" + w.tag, "/w0rktree-" + w.tag, "/ws-" + w.tag + "\"", "m-" + w.tag, "file-" + w.tag, "src-" + w.tag, "docs/a-" + w.tag, "cfggrp-" + w.tag}
}

// fingerprint is what a tenant holds, read through its own view, so the suite can tell
// that no call changed another tenant's rows.
func fingerprint(t *testing.T, st store.Store, w tenantWorld) string {
	t.Helper()
	ctx := context.Background()
	var parts []any
	add := func(v any, err error) {
		if err != nil {
			v = err.Error()
		}
		parts = append(parts, v)
	}
	add(st.Workspaces(ctx))
	add(st.Repos(ctx, w.ws))
	add(st.Lanes(ctx, w.repo))
	add(st.Runs(ctx, w.lane, "", 100))
	add(st.Events(ctx, w.run))
	add(st.Decisions(ctx, ""))
	add(st.Requests(ctx))
	add(st.Feed(ctx, 0, 1000))
	add(st.Setting(ctx, w.setKey))
	add(st.Reservations(ctx, w.repo))
	add(st.Conversations(ctx, 0))
	add(st.NextItems(ctx))
	add(st.Topics(ctx))
	add(st.Questions(ctx, w.ws, ""))
	add(st.Artifact(ctx, w.art))
	add(st.(store.SettingsStore).TenantSettings(ctx))
	b, _ := json.Marshal(parts)
	return string(b)
}

// leakRig is a daemon with two tenants and a session for each user.
type leakRig struct {
	s       *Server
	base    string
	client  *http.Client
	cookies map[string]*http.Cookie
	csrf    map[string]string
	// tokens are the scoped tokens a caller of the suite calls with, by its name
	// ("worker", "desk"); mintCallers makes them.
	tokens map[string]string
	// workerRun is the run the worker token is for.
	workerRun int64
}

// mintCallers gives the rig a worker token for the run of own and a desk token for its
// workspace, acting for the user named: both act in own's tenant.
func (rig *leakRig) mintCallers(t *testing.T, own tenantWorld, user string) {
	t.Helper()
	u, err := rig.s.users().UserByAlias(context.Background(), auth.AliasLocal, user)
	if err != nil {
		t.Fatal(err)
	}
	// The run the worker is for, started by the user.
	run, err := rig.s.Store.CreateRun(context.Background(), store.Run{LaneID: own.lane, Agent: "claude", State: store.RunFailed, StartedBy: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := rig.s.MintWorker(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	deskTok, err := rig.s.MintDeskTurn(desk.TokenFor{Human: true, Session: "leak", Workspace: own.ws, User: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	rig.tokens = map[string]string{"worker": worker, "desk": deskTok}
	rig.workerRun = run.ID
}

// signInValue is the sign-in kept for a world: an API key that names its secret word.
func signInValue(w tenantWorld, user int64) string {
	return fmt.Sprintf("sk-ant-api03-%s-user%d-padding", w.secret, user)
}

// victimMember is the member of the tenant whose sign-in is kept for them.
func (rig *leakRig) victimMember(t *testing.T, tenant int64) int64 {
	t.Helper()
	name := "alice"
	if tenant == otherTenant {
		name = "bob"
	}
	u, err := rig.s.users().UserByAlias(context.Background(), auth.AliasLocal, name)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

// seedSignIns keeps a Claude sign-in for the tenant and for its member, in w's words.
func (rig *leakRig) seedSignIns(t *testing.T, tenant int64, w tenantWorld) {
	t.Helper()
	for _, user := range []int64{0, rig.victimMember(t, tenant)} {
		if _, err := rig.s.signIns().Put("claude", signInValue(w, user), tenant, user, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

// keptSignIns checks that the tenant's sign-ins seeded by seedSignIns are still kept,
// unchanged, after every call of the suite.
func (rig *leakRig) keptSignIns(t *testing.T, tenant int64, w tenantWorld) {
	t.Helper()
	for _, user := range []int64{0, rig.victimMember(t, tenant)} {
		set, _, err := rig.s.signIns().Env("claude", tenant, user)
		if want := "ANTHROPIC_API_KEY=" + signInValue(w, user); err != nil || len(set) != 1 || set[0] != want {
			t.Errorf("the other tenant's sign-in for user %d changed: %v %v", user, set, err)
		}
	}
}

// leakDaemon starts a daemon over a store with tenants default and other, the users
// alice (member of default), bob (member of other) and victor (viewer in default), and
// what seed puts in it.
//
// Each opt changes the server before it starts.
func leakDaemon(t *testing.T, seed func(st store.Store), opts ...func(*Server)) *leakRig {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "s.db")
	st, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO tenants (id, slug, name, created) VALUES (?, 'other', 'Other', '2026-11-27T00:00:00Z'), (?, 'spare', 'Spare', '2026-11-27T00:00:00Z')`, otherTenant, spareTenant); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	users := st.Users()
	ids := map[string]int64{}
	for _, u := range []struct {
		name, tenant string
		role         auth.Role
	}{{"alice", "default", auth.RoleMember}, {"bob", "other", auth.RoleMember}, {"victor", "default", auth.RoleViewer}} {
		got, err := users.AddUser(ctx, u.name, u.tenant, u.role, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		ids[u.name] = got.ID
	}
	seed(st)
	// Background work is kept still, so the two daemons of a comparison differ only in
	// their rows: the desk never wakes by itself, and the suite waits for routing and the
	// other start-up passes to finish (quiesce) before it compares.
	cfg := config.Default()
	cfg.Desk.Wake = config.WakeNever
	// Each daemon has its own config file with the same text, so the default tenant's
	// settings lie over the same config in both; volatile hides the file's directory in an
	// answer that names it.
	cfgPath := filepath.Join(t.TempDir(), leakConfigName)
	if err := os.WriteFile(cfgPath, []byte("desk:\n  wake: never\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewServer(st, cfg, cfgPath, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.DeskAgent = nopDesk{}
	for _, o := range opts {
		o(s)
	}
	s.Runner = &dispatch.Runner{Store: st, Config: cfg, Dir: filepath.Join(t.TempDir(), "runs"), Log: s.Log}
	rtPath := filepath.Join(t.TempDir(), "daemon.json")
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- s.Run(rctx, rtPath) }()
	t.Cleanup(func() { cancel(); <-done; st.Close() })
	var base string
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if rt, err := ReadRuntime(rtPath); err == nil {
			base = "http://" + rt.Addr
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon never wrote its runtime file")
		}
	}
	rig := &leakRig{s: s, base: base, cookies: map[string]*http.Cookie{}, csrf: map[string]string{},
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for name, id := range ids {
		val, ws, err := s.web.startFor(s.listenPort(), true, id)
		if err != nil {
			t.Fatal(err)
		}
		rig.cookies[name] = &http.Cookie{Name: "shepherd_" + s.listenPort(), Value: val}
		rig.csrf[name] = ws.csrf
	}
	// The Crook log starts with the daemon: wait until it records, so that both daemons of
	// a comparison log every verdict of the suite's calls.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		rig.call(t, "victor", http.MethodDelete, api.PathWebSessions, nil, nil)
		if cs, _ := st.CrookCounts(ctx, time.Time{}); len(cs) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Crook log never recorded a verdict")
		}
	}
	rig.settleCrook(t)
	// Routing runs once at start over the requests a previous daemon left: wait until none
	// is still pending, then until nothing in the store moves.
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		qs, err := st.Requests(ctx, store.RequestPending)
		if err == nil && len(qs) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("requests still pending after start: %+v", qs)
		}
	}
	rig.quiesce(t, 10, 30*time.Millisecond)
	return rig
}

// stillness is what background work changes in the store, across every tenant.
func (rig *leakRig) stillness() string {
	ctx := context.Background()
	st := rig.s.Store
	var parts []any
	add := func(v any, _ error) { parts = append(parts, v) }
	add(st.LastFeed(ctx))
	add(st.Requests(ctx))
	add(st.Topics(ctx))
	add(st.Decisions(ctx, ""))
	add(st.NextItems(ctx))
	add(st.CrookCounts(ctx, time.Time{}))
	b, _ := json.Marshal(parts)
	return string(b)
}

// quiesce waits until the store has not changed for n looks, every gap apart: no
// background pass and no queued Crook verdict is still writing.
func (rig *leakRig) quiesce(t *testing.T, n int, gap time.Duration) {
	t.Helper()
	last, same := rig.stillness(), 0
	for deadline := time.Now().Add(30 * time.Second); same < n; {
		time.Sleep(gap)
		if now := rig.stillness(); now == last {
			same++
		} else {
			last, same = now, 0
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon never went still")
		}
	}
}

// call makes one request as the user, as their browser would, and returns the status and
// the body. A stream is read for a moment and cut.
func (rig *leakRig) call(t *testing.T, user, method, path string, body any, hdr map[string]string) (int, string) {
	t.Helper()
	// Crook has one recorder for the process, the last daemon's to start: this daemon's
	// verdicts go to its own store, written as they are made.
	crook.SetRecorder(syncCrook{&crookRecorder{st: rig.s.Store}}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, _ := http.NewRequestWithContext(ctx, method, rig.base+path, rd)
	switch {
	case user == "operator":
		// The operator token, naming the other tenant, as shepherd --tenant other does.
		req.Header.Set("Authorization", "Bearer "+rig.s.Token)
		req.Header.Set(api.TenantHeader, "other")
	case rig.tokens[user] != "":
		// A run's or the desk's token, which names no tenant: it acts in its own.
		req.Header.Set("Authorization", "Bearer "+rig.tokens[user])
	default:
		req.AddCookie(rig.cookies[user])
	}
	req.Header.Set("Origin", rig.base)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set(api.CSRFHeader, rig.csrf[user])
	req.Header.Set("Last-Event-ID", "0")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := rig.client.Do(req)
	if err != nil {
		return 0, "(no answer: " + err.Error() + ")"
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// syncCrook writes each verdict to the recorder's store at once.
type syncCrook struct{ r *crookRecorder }

func (c syncCrook) Record(ctx context.Context, e crook.Entry) error {
	return c.r.write(ctx, queuedFor(ctx, e))
}

var unknownField = regexp.MustCompile(`json: unknown field "([^"]+)"`)

// send is call with a body shaped to the route: a field the route's body does not take is
// dropped and the call made again, so every route gets the victim's ids in every field it
// reads. A route that ends the caller's session gets them a fresh one after.
func (rig *leakRig) send(t *testing.T, user, pattern, method, path string, body map[string]any) (int, string) {
	t.Helper()
	var b map[string]any
	if body != nil {
		b = map[string]any{}
		for k, v := range body {
			b[k] = v
		}
	}
	for {
		var code int
		var out string
		if b == nil {
			code, out = rig.call(t, user, method, path, nil, nil)
		} else {
			code, out = rig.call(t, user, method, path, b, nil)
		}
		var e api.Error
		_ = json.Unmarshal([]byte(out), &e)
		m := unknownField.FindStringSubmatch(e.Error)
		if code == http.StatusBadRequest && m != nil && b != nil {
			if _, ok := b[m[1]]; ok {
				delete(b, m[1])
				continue
			}
		}
		if rig.cookies[user] != nil && (strings.Contains(pattern, "signout") || strings.Contains(pattern, "/revoke")) {
			rig.resession(t, user)
		}
		return code, out
	}
}

// resession gives the user a new browser session.
func (rig *leakRig) resession(t *testing.T, user string) {
	t.Helper()
	id := map[string]int64{}
	for name := range rig.cookies {
		u, err := rig.s.users().UserByAlias(context.Background(), auth.AliasLocal, name)
		if err != nil {
			t.Fatal(err)
		}
		id[name] = u.ID
	}
	val, ws, err := rig.s.web.startFor(rig.s.listenPort(), true, id[user])
	if err != nil {
		t.Fatal(err)
	}
	rig.cookies[user].Value, rig.csrf[user] = val, ws.csrf
}

// allRoutes are the routes the daemon serves through guard: the mux's, as Handler
// registered them, and the few served before it.
func allRoutes(s *Server) []string {
	out := append(append([]string{}, s.routes...), outsideMux...)
	sort.Strings(out)
	return out
}

// target fills a route's pattern with the victim's ids: the path's wildcards, a query
// naming them all, and a body naming them all.
func target(pattern string, v tenantWorld) (method, path string, body map[string]any) {
	method, p, _ := strings.Cut(pattern, " ")
	idFor := map[string]string{
		api.PathLanes: fmt.Sprint(v.lane), api.PathRuns: fmt.Sprint(v.run), api.PathRepos: fmt.Sprint(v.repo),
		api.PathWorkspaces: fmt.Sprint(v.ws), api.PathDecisions: fmt.Sprint(v.dec), api.PathRequests: fmt.Sprint(v.req),
		api.PathArtifacts: fmt.Sprint(v.art), api.PathNext: fmt.Sprint(v.next), api.PathTopics: fmt.Sprint(v.topic),
		api.PathQuestions: fmt.Sprint(v.question), api.PathSessions: v.conv, api.PathCrookVerdicts: fmt.Sprint(v.crook),
		api.PathDeskAttachments: fmt.Sprint(v.attach),
	}
	if i := strings.Index(p, "/{id}"); i >= 0 {
		id, ok := idFor[p[:i]]
		if !ok {
			id = "1"
		}
		p = strings.Replace(p, "{id}", id, 1)
	}
	name := "nobody"
	if strings.HasPrefix(p, api.PathGroups) || strings.HasPrefix(p, api.PathLegacyProjects) {
		name = v.group
	}
	p = strings.Replace(p, "{name}", name, 1)
	p = strings.Replace(p, "{key}", v.setKey, 1)
	p = strings.Replace(p, "{agent}", "claude", 1)
	// A read through a worker's link names the worker's path: its lanes, with the
	// victim's ids in the query.
	p = strings.Replace(p, "{path...}", "lanes", 1)
	q := url.Values{}
	for k, val := range map[string]int64{"workspace_id": v.ws, "repo_id": v.repo, "lane_id": v.lane, "run_id": v.run, "id": v.run, "item": v.next, "topic": v.topic} {
		q.Set(k, fmt.Sprint(val))
	}
	q.Set("path", v.repoPath)
	q.Set("lane", v.laneName)
	q.Set("group", v.group)
	q.Set("after", "0")
	path = p + "?" + q.Encode()
	body = map[string]any{
		"workspace_id": v.ws, "repo_id": v.repo, "lane_id": v.lane, "run_id": v.run, "continue": v.run, "item": v.next,
		"item_id": v.next, "for_item": v.next, "topic_id": v.topic, "decision": v.dec, "request": v.req,
		"path": v.repoPath, "lane": v.laneName, "tag": v.tagName, "name": "renamed", "task": "x", "agent": "claude",
		"answer": "x", "question": "x", "text": "x", "title": "x", "paths": []string{"a"}, "repos": []string{v.repoPath},
		"key": v.setKey, "value": "x", "add": []string{"a/b/**"},
	}
	return method, path, body
}

// leakConfigName is the name of each leak daemon's config file, in a directory of its own.
const leakConfigName = "shepherd-leak-config.yaml"

// volatile are the parts of an answer that differ between two daemons for reasons of
// their own: times, ports, tokens and process ids.
var volatile = []*regexp.Regexp{
	regexp.MustCompile(`[^"\s]*` + regexp.QuoteMeta(leakConfigName)),
	regexp.MustCompile(`\d{4}-\d\d-\d\d[T ][0-9:.]+(Z|[+-]\d\d:?\d\d)?( [A-Z]{3,4})?`),
	regexp.MustCompile(`127\.0\.0\.1:\d+`),
	regexp.MustCompile(`shepherd_\d+`),
	regexp.MustCompile(`[0-9a-f]{32,}`),
	regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`),
	regexp.MustCompile(`"(pid|uptime_seconds|ms|age_seconds|took_ms|elapsed_ms|next_check|seconds)":\s*[0-9.]+`),
	regexp.MustCompile(`\d+(\.\d+)?(ms|µs|s) ago`),
	regexp.MustCompile(`"version":"[0-9a-f]+"`),
}

func normalize(s string) string {
	for _, re := range volatile {
		s = re.ReplaceAllString(s, "~")
	}
	return s
}

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// settleCrook waits until the Crook log's writer has caught up: its verdicts are written
// from a queue, so two daemons can be a verdict apart for a moment.
func (rig *leakRig) settleCrook(t *testing.T) {
	t.Helper()
	count := func() int {
		cs, _ := rig.s.Store.CrookCounts(context.Background(), time.Time{})
		n := 0
		for _, c := range cs {
			n += c.Proceed + c.Ask + c.Hold + c.Refuse
		}
		return n
	}
	last, same := count(), 0
	for same < 3 {
		time.Sleep(15 * time.Millisecond)
		if n := count(); n == last {
			same++
		} else {
			last, same = n, 0
		}
	}
}

// A member of one tenant, calling every route with another tenant's ids, sees nothing of
// that tenant's, and nor does the operator token naming a tenant: the answer is the same whether the other tenant has one copy of its rows
// or two, and names none of its words.
//
// A run's token and the desk's are callers too: each acts in the tenant of its run or
// workspace, as the user who started the run or sent the turn, and is held to the same.
// The worker calls its own run's routes with its own run in the path (the victim's ids in
// the query and body), and every other route with the victim's.
func TestNoRouteCrossesTenants(t *testing.T) {
	for _, c := range []struct {
		user           string
		own, victim    int64
		ownTag, vicTag string
		// actsFor is whom a worker or desk token acts for.
		actsFor string
	}{
		{"alice", store.DefaultTenantID, otherTenant, "alpha", "victim", ""},
		{"bob", otherTenant, store.DefaultTenantID, "bravo", "prey", ""},
		{"operator", otherTenant, store.DefaultTenantID, "oscar", "quarry", ""},
		{"worker", otherTenant, store.DefaultTenantID, "whiskey", "wolf", "bob"},
		{"worker", store.DefaultTenantID, otherTenant, "willow", "weasel", "alice"},
		{"desk", otherTenant, store.DefaultTenantID, "delta", "dingo", "bob"},
	} {
		t.Run(c.user+"-"+c.ownTag, func(t *testing.T) {
			var vic, own tenantWorld
			seed := func(extra bool) func(store.Store) {
				return func(st store.Store) {
					own = seedWorld(t, st.ForTenant(c.own), c.ownTag)
					vic = seedWorld(t, st.ForTenant(c.victim), c.vicTag)
					spare := st.ForTenant(spareTenant)
					if extra {
						spare = st.ForTenant(c.victim)
					}
					seedWorld(t, spare, c.vicTag+"x")
				}
			}
			one := leakDaemon(t, seed(false))
			vicOne := vic
			two := leakDaemon(t, seed(true))
			if vic != vicOne {
				t.Fatalf("the two daemons' victim rows differ: %+v and %+v", vicOne, vic)
			}
			// Agent sign-ins live in the daemon's home, not the store: the second daemon
			// keeps the victim tenant's (its own and a member's), the first the same in the
			// spare tenant, and each value carries the victim's secret word.
			one.seedSignIns(t, spareTenant, vic)
			two.seedSignIns(t, c.victim, vic)
			defer two.keptSignIns(t, c.victim, vic)
			if c.actsFor != "" {
				one.mintCallers(t, own, c.actsFor)
				two.mintCallers(t, own, c.actsFor)
				if one.workerRun != two.workerRun {
					t.Fatalf("the two daemons' worker runs differ: %d and %d", one.workerRun, two.workerRun)
				}
			}
			before := fingerprint(t, one.s.Store.ForTenant(c.victim), vic)
			defer func() {
				if after := fingerprint(t, one.s.Store.ForTenant(c.victim), vic); normalize(after) != normalize(before) {
					t.Errorf("calls as %s changed the other tenant's rows:\n before %.2000s\n after  %.2000s", c.user, before, after)
				}
			}()
			routes := allRoutes(one.s)
			if len(routes) < 100 {
				t.Fatalf("only %d routes listed", len(routes))
			}
			for _, pattern := range routes {
				method, path, body := target(pattern, vic)
				if c.user == "worker" && strings.HasPrefix(pattern, method+" "+api.PathRuns+"/{id}") {
					path = strings.Replace(path, fmt.Sprintf("%s/%d", api.PathRuns, vic.run), fmt.Sprintf("%s/%d", api.PathRuns, one.workerRun), 1)
				}
				var b map[string]any
				if method != http.MethodGet {
					b = body
				}
				// Both daemons still before each comparison, so that what one did in the
				// background and the other has not yet is never taken for a leak.
				one.quiesce(t, 3, 10*time.Millisecond)
				two.quiesce(t, 3, 10*time.Millisecond)
				if strings.Contains(pattern, "/crook/") {
					one.settleCrook(t)
					two.settleCrook(t)
				}
				unused := vic.unused()
				extra := vic
				extra.tag, extra.secret, extra.laneName = vic.tag+"x", vic.secret+"x", vic.laneName+"x"
				c1, a1 := one.send(t, c.user, pattern, method, path, b)
				c2, a2 := two.send(t, c.user, pattern, method, path, b)
				// The same call with ids no tenant has: another tenant's id must answer as
				// an unused one does, so a refusal says nothing of what exists.
				um, upath, ubody := target(pattern, unused)
				if c.user == "worker" && strings.HasPrefix(pattern, um+" "+api.PathRuns+"/{id}") {
					upath = strings.Replace(upath, fmt.Sprintf("%s/%d", api.PathRuns, unused.run), fmt.Sprintf("%s/%d", api.PathRuns, one.workerRun), 1)
				}
				if um == http.MethodGet {
					ubody = nil
				}
				u1, ua1 := one.send(t, c.user, pattern, um, upath, ubody)
				two.send(t, c.user, pattern, um, upath, ubody)
				// (A call the other tenant's ids did not stop is not compared: its
				// effects, a row made, change what the second call meets.)
				if c1 >= 400 && (c1 != u1 || normalize(a1) != normalize(unused.asVictim(ua1, vic))) {
					t.Errorf("%s as %s answers another tenant's ids unlike unused ones:\n other: %d %.500s\n unused: %d %.500s", pattern, c.user, c1, a1, u1, ua1)
				}
				if method == http.MethodGet {
					// And with no query, for the route's whole list.
					bare, _, _ := strings.Cut(path, "?")
					d1, b1 := one.send(t, c.user, pattern, method, bare, nil)
					d2, b2 := two.send(t, c.user, pattern, method, bare, nil)
					c1, c2, a1, a2 = c1*1000+d1, c2*1000+d2, a1+"\n--\n"+b1, a2+"\n--\n"+b2
				}
				for _, word := range append(vic.words(), extra.words()...) {
					if strings.Contains(a1, word) || strings.Contains(a2, word) {
						t.Errorf("%s as %s shows the other tenant's rows (%q): %.300s", pattern, c.user, word, a1+a2)
					}
				}
				if c1 != c2 || normalize(a1) != normalize(a2) {
					t.Errorf("%s as %s answers differently as the other tenant's rows change:\n one: %d %.3000s\n two: %d %.3000s", pattern, c.user, c1, normalize(a1), c2, normalize(a2))
				}
				// The caller's own row in the path, the other tenant's ids in the query and
				// body, against the same with ids no row has: a handler that looks a body's
				// id up past the tenant's view would answer the two apart.
				if strings.Contains(pattern, "{id}") && method != http.MethodGet {
					mixed := func(w tenantWorld) (string, map[string]any) {
						_, op, _ := target(pattern, own)
						if c.user == "worker" && strings.HasPrefix(pattern, method+" "+api.PathRuns+"/{id}") {
							op = strings.Replace(op, fmt.Sprintf("%s/%d", api.PathRuns, own.run), fmt.Sprintf("%s/%d", api.PathRuns, one.workerRun), 1)
						}
						_, wp, wb := target(pattern, w)
						opPath, _, _ := strings.Cut(op, "?")
						_, wq, _ := strings.Cut(wp, "?")
						return opPath + "?" + wq, wb
					}
					mp, mb := mixed(vic)
					one.quiesce(t, 3, 10*time.Millisecond)
					two.quiesce(t, 3, 10*time.Millisecond)
					m1, ma1 := one.send(t, c.user, pattern, method, mp, mb)
					two.send(t, c.user, pattern, method, mp, mb)
					up, ub := mixed(unused)
					n1, na1 := one.send(t, c.user, pattern, method, up, ub)
					two.send(t, c.user, pattern, method, up, ub)
					if m1 >= 400 && (m1 != n1 || normalize(ma1) != normalize(unused.asVictim(na1, vic))) {
						t.Errorf("%s as %s on its own row answers another tenant's body ids unlike unused ones:\n other: %d %.500s\n unused: %d %.500s", pattern, c.user, m1, ma1, n1, na1)
					}
					for _, word := range vic.words() {
						if strings.Contains(ma1, word) {
							t.Errorf("%s as %s on its own row shows the other tenant's (%q): %.300s", pattern, c.user, word, ma1)
						}
					}
				}
				// And with the caller's own ids: acting on its own rows must neither show
				// the other tenant's nor write into it (the fingerprint, at the end).
				om, opath, obody := target(pattern, own)
				if c.user == "worker" && strings.HasPrefix(pattern, om+" "+api.PathRuns+"/{id}") {
					opath = strings.Replace(opath, fmt.Sprintf("%s/%d", api.PathRuns, own.run), fmt.Sprintf("%s/%d", api.PathRuns, one.workerRun), 1)
				}
				if om == http.MethodGet {
					obody = nil
				}
				one.quiesce(t, 3, 10*time.Millisecond)
				two.quiesce(t, 3, 10*time.Millisecond)
				e1, o1 := one.send(t, c.user, pattern, om, opath, obody)
				e2, o2 := two.send(t, c.user, pattern, om, opath, obody)
				for _, word := range append(vic.words(), extra.words()...) {
					if strings.Contains(o1, word) || strings.Contains(o2, word) {
						t.Errorf("%s as %s on its own rows shows the other tenant's (%q): %.300s", pattern, c.user, word, o1+o2)
					}
				}
				if e1 != e2 || normalize(o1) != normalize(o2) {
					t.Errorf("%s as %s on its own rows answers differently as the other tenant's rows change:\n one: %d %.2000s\n two: %d %.2000s", pattern, c.user, e1, normalize(o1), e2, normalize(o2))
				}
			}
		})
	}
}

// selfService are the writes a viewer may make: their own session and devices.
var selfService = map[string]string{
	"POST " + api.PathWebSignout:               "ends the viewer's own session",
	"POST " + api.PathWebSignoutAll:            "ends the viewer's own sessions and tokens",
	"POST " + api.PathDevices + "/{id}/revoke": "ends one of the viewer's own device tokens",
}

// A viewer reads and changes nothing: every route but a GET, and the viewer's own
// sessions, is refused, before anything is looked up.
func TestViewerIsRefusedEveryWrite(t *testing.T) {
	var own tenantWorld
	rig := leakDaemon(t, func(st store.Store) { own = seedWorld(t, st.ForTenant(store.DefaultTenantID), "own") })
	n := 0
	for _, pattern := range allRoutes(rig.s) {
		if strings.HasPrefix(pattern, "GET ") || selfService[pattern] != "" {
			continue
		}
		n++
		method, path, body := target(pattern, own)
		code, out := rig.send(t, "victor", pattern, method, path, body)
		if code != http.StatusForbidden {
			t.Errorf("%s as a viewer: %d %.200s, want 403", pattern, code, out)
		}
	}
	if n < 60 {
		t.Fatalf("only %d write routes", n)
	}
}

// Every route the router serves has a rule, and every rule a route: the table cannot go
// stale either way.
func TestEveryRouteHasARole(t *testing.T) {
	s, _ := newServer(t)
	seen := map[string]bool{}
	for _, p := range allRoutes(s) {
		seen[p] = true
		if _, ok := routeRules[p]; !ok {
			t.Errorf("%s has no rule", p)
		}
	}
	for p := range routeRules {
		if !seen[p] {
			t.Errorf("routeRules has %s, which no route serves", p)
		}
	}
}
