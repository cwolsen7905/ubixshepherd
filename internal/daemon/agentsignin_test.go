package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

const (
	testOAuth  = "sk-ant-oat01-alicealicealicealice-0001"
	testAPIKey = "sk-ant-api03-othertenantothertenant-0002"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A member keeps their own sign-in, an admin or the operator the tenant's; status shows
// kind and time, never the value; another tenant's member neither sees nor removes it; and
// the value reaches only the agent environment of its own tenant's work, never a log.
func TestAgentSignInScopes(t *testing.T) {
	logs := &lockedBuf{}
	rig := leakDaemon(t, func(store.Store) {}, func(s *Server) {
		s.Log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	ctx := context.Background()
	id := func(name string) int64 {
		u, err := rig.s.users().UserByAlias(ctx, auth.AliasLocal, name)
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	alice, bob := id("alice"), id("bob")
	view := func(user, method, path string, body any, want int) (api.AgentSignIn, string) {
		t.Helper()
		code, out := rig.call(t, user, method, path, body, nil)
		if code != want {
			t.Fatalf("%s %s as %s: %d %s, want %d", method, path, user, code, out, want)
		}
		for _, v := range []string{testOAuth, testAPIKey} {
			if strings.Contains(out, v) {
				t.Fatalf("%s %s as %s answered a kept value: %s", method, path, user, out)
			}
		}
		var a api.AgentSignIn
		json.Unmarshal([]byte(out), &a)
		return a, out
	}
	list := func(user string) api.AgentSignIn {
		t.Helper()
		_, out := view(user, http.MethodGet, api.PathAgentSignIns, nil, http.StatusOK)
		var l api.AgentSignIns
		if err := json.Unmarshal([]byte(out), &l); err != nil || len(l.Agents) != 1 || l.Agents[0].Agent != "claude" {
			t.Fatalf("list as %s: %s", user, out)
		}
		return l.Agents[0]
	}

	got, _ := view("alice", http.MethodPost, api.PathAgentSignIn("claude"), api.SetAgentSignIn{Value: " " + testOAuth + "\n"}, http.StatusOK)
	if got.User == nil || got.User.Kind != "oauth_token" || got.User.Set.IsZero() || got.Tenant != nil || !got.ForUser || got.CanTenant {
		t.Errorf("alice's sign-in: %+v", got)
	}
	// The tenant's is an admin's; a viewer keeps none; a bad value is refused unechoed.
	view("alice", http.MethodPost, api.PathAgentSignIn("claude"), api.SetAgentSignIn{Value: testOAuth, Scope: "tenant"}, http.StatusForbidden)
	view("victor", http.MethodPost, api.PathAgentSignIn("claude"), api.SetAgentSignIn{Value: testOAuth}, http.StatusForbidden)
	if _, out := view("alice", http.MethodPost, api.PathAgentSignIn("claude"), api.SetAgentSignIn{Value: "ghp_notakeynotakeynotakey"}, http.StatusBadRequest); strings.Contains(out, "notakey") {
		t.Errorf("the refusal echoed the value: %s", out)
	}
	view("alice", http.MethodPost, api.PathAgentSignIn("nope"), api.SetAgentSignIn{Value: testOAuth}, http.StatusNotFound)
	// The operator token names tenant other: it keeps that tenant's.
	got, _ = view("operator", http.MethodPost, api.PathAgentSignIn("claude"), api.SetAgentSignIn{Value: testAPIKey}, http.StatusOK)
	if got.Tenant == nil || got.Tenant.Kind != "api_key" || got.User != nil || got.ForUser || !got.CanTenant {
		t.Errorf("the operator's sign-in: %+v", got)
	}

	if a := list("alice"); a.User == nil || a.Tenant != nil {
		t.Errorf("alice sees %+v", a)
	}
	// The desk, in a turn alice started in her tenant's workspace, sees her own sign-in
	// as well as the tenant's, so it never says there is none while her turns use hers.
	ws, err := rig.s.Store.ForTenant(store.DefaultTenantID).SaveWorkspace(ctx, store.Workspace{Name: "d", Path: "/d"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []struct {
		name string
		user int64
	}{{"desk-alice", alice}, {"desk-shepherd", 0}} {
		tok, err := rig.s.MintDeskTurn(desk.TokenFor{Human: turn.user != 0, Session: "s", User: turn.user, Workspace: ws.ID})
		if err != nil {
			t.Fatal(err)
		}
		if rig.tokens == nil {
			rig.tokens = map[string]string{}
		}
		rig.tokens[turn.name] = tok
	}
	if d := list("desk-alice"); d.User == nil || d.User.Kind != "oauth_token" || !d.ForUser || d.CanTenant {
		t.Errorf("the desk in alice's turn sees %+v", d)
	}
	if d := list("desk-shepherd"); d.User != nil || d.ForUser {
		t.Errorf("the desk in a turn Shepherd started sees %+v", d)
	}
	// Keeping one stays the browser's.
	view("desk-alice", http.MethodPost, api.PathAgentSignIn("claude"), api.SetAgentSignIn{Value: testOAuth}, http.StatusForbidden)
	if b := list("bob"); b.User != nil || b.Tenant == nil || b.Tenant.Kind != "api_key" {
		t.Errorf("bob sees %+v", b)
	}
	if v := list("victor"); v.User != nil || v.Tenant != nil {
		t.Errorf("victor sees %+v", v)
	}
	// Bob's sign-out is his own: alice's stays.
	view("bob", http.MethodPost, api.PathAgentSignOut("claude"), nil, http.StatusOK)

	env := func(tenant, user int64) []string {
		t.Helper()
		set, _, err := rig.s.AgentEnv(ctx, "claude", tenant, user)
		if err != nil {
			t.Fatal(err)
		}
		return set
	}
	if got := env(store.DefaultTenantID, alice); !slices.Equal(got, []string{"CLAUDE_CODE_OAUTH_TOKEN=" + testOAuth}) {
		t.Errorf("alice's work in default: %v", got)
	}
	if got := env(store.DefaultTenantID, 0); got != nil {
		t.Errorf("Shepherd's own work in default got %v", got)
	}
	if got := env(otherTenant, bob); !slices.Equal(got, []string{"ANTHROPIC_API_KEY=" + testAPIKey}) {
		t.Errorf("bob's work in other: %v", got)
	}
	if got := env(spareTenant, alice); got != nil {
		t.Errorf("a tenant with none got %v", got)
	}
	// A desk turn reads the tenant of its workspace.
	ws, err = rig.s.Store.ForTenant(otherTenant).SaveWorkspace(ctx, store.Workspace{Name: "o", Path: "/o"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if set, _, err := rig.s.deskSignIn(ctx, ws.ID, alice); err != nil || !slices.Equal(set, []string{"ANTHROPIC_API_KEY=" + testAPIKey}) {
		t.Errorf("a desk turn in other's workspace: %v %v", set, err)
	}

	if runtime.GOOS != "windows" {
		p := filepath.Join(rig.s.Home, SignInDir, "t1", "u"+itoa(alice), "claude.json")
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
	got, _ = view("alice", http.MethodPost, api.PathAgentSignOut("claude"), api.RemoveAgentSignIn{Scope: "user"}, http.StatusOK)
	if got.User != nil {
		t.Errorf("after sign-out: %+v", got)
	}
	if got := env(store.DefaultTenantID, alice); got != nil {
		t.Errorf("after sign-out alice's work got %v", got)
	}
	for _, v := range []string{testOAuth, testAPIKey} {
		if strings.Contains(logs.String(), v) {
			t.Errorf("the log holds a value:\n%s", logs.String())
		}
	}
}
