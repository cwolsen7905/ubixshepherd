package daemon

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/auth"
	"github.com/ubixsys/ubixshepherd/internal/desk"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// captureDesk is a desk agent that keeps every turn's message and seed summary.
type captureDesk struct {
	mu   sync.Mutex
	seen []string
}

func (c *captureDesk) Turn(_ context.Context, s desk.Spec, emit func(desk.Line)) error {
	c.mu.Lock()
	c.seen = append(c.seen, s.Message, s.Seed)
	c.mu.Unlock()
	emit(desk.Line{Kind: store.DeskAssistant, Text: "noted"})
	return nil
}

func (c *captureDesk) all() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.seen, "\n")
}

func (c *captureDesk) turns() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.seen) / 2
}

// The front desk is the default tenant's: what it is told at each turn (the topics at
// the head, a new session's summary of next-up items and spend) holds nothing of another
// tenant's, and another tenant's workspace has no desk.
func TestDeskSeesOnlyTheDefaultTenant(t *testing.T) {
	agent := &captureDesk{}
	var def, vic tenantWorld
	rig := leakDaemon(t, func(st store.Store) {
		def = seedWorld(t, st.ForTenant(store.DefaultTenantID), "dsk")
		vic = seedWorld(t, st.ForTenant(otherTenant), "dvic")
	}, func(s *Server) { s.DeskAgent = agent })
	turn := func(text string) {
		t.Helper()
		n := agent.turns()
		if code, out := rig.call(t, "alice", http.MethodPost, api.PathDeskTurn, api.DeskTurn{WorkspaceID: def.ws, Text: text}, nil); code != http.StatusOK && code != http.StatusAccepted {
			t.Fatalf("desk turn: %d %s", code, out)
		}
		for deadline := time.Now().Add(10 * time.Second); agent.turns() <= n; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the desk never took the turn")
			}
		}
	}
	turn("hello")
	// A new session starts from a summary of the work and the spend.
	if code, out := rig.call(t, "alice", http.MethodPost, api.PathDeskNew, map[string]any{"workspace_id": def.ws}, nil); code >= 300 {
		t.Fatalf("new desk session: %d %s", code, out)
	}
	turn("again")
	seen := agent.all()
	if !strings.Contains(seen, def.secret) {
		t.Errorf("the desk was told nothing of its own tenant (the check would pass vacuously):\n%s", seen)
	}
	for _, w := range append(vic.words(), "topic "+vic.secret, "next "+vic.secret) {
		if strings.Contains(seen, w) {
			t.Errorf("the desk was told of the other tenant's %q:\n%.2000s", w, seen)
		}
	}
	if _, err := rig.s.desks.For(store.Workspace{ID: vic.ws, Name: vic.wsName}); err != desk.ErrNotServed {
		t.Errorf("a desk for the other tenant's workspace: %v, want ErrNotServed", err)
	}
}

// A run's or the desk's token is held to the role of the user it acts for: a desk turn a
// member sent cannot do what only an admin may, and nor can a turn Shepherd started. A
// turn the operator sent is the operator's.
func TestTokensKeepTheirUsersRole(t *testing.T) {
	ctx := context.Background()
	var def tenantWorld
	rig := leakDaemon(t, func(st store.Store) { def = seedWorld(t, st.ForTenant(store.DefaultTenantID), "role") })
	alice, err := rig.s.users().UserByAlias(ctx, auth.AliasLocal, "alice")
	if err != nil {
		t.Fatal(err)
	}
	member, err := rig.s.MintDeskTurn(desk.TokenFor{Human: true, Workspace: def.ws, User: alice.ID})
	if err != nil {
		t.Fatal(err)
	}
	event, err := rig.s.MintDeskTurn(desk.TokenFor{Workspace: def.ws})
	if err != nil {
		t.Fatal(err)
	}
	operator, err := rig.s.MintDeskTurn(desk.TokenFor{Human: true, Workspace: def.ws})
	if err != nil {
		t.Fatal(err)
	}
	unmanage := api.PathRepos + "/" + itoa(def.repo) + "/unmanage"
	for name, tok := range map[string]string{"a member's turn": member, "Shepherd's turn": event} {
		rig.tokens = map[string]string{"t": tok}
		code, out := rig.call(t, "t", http.MethodPost, unmanage, nil, nil)
		if code != http.StatusForbidden || !strings.Contains(out, "needs admin") {
			t.Errorf("%s unmanages a repo: %d %s, want 403", name, code, out)
		}
		if code, out := rig.call(t, "t", http.MethodGet, api.PathRepos+"?workspace_id="+itoa(def.ws), nil, nil); code != http.StatusOK {
			t.Errorf("%s lists repos: %d %s", name, code, out)
		}
	}
	rig.tokens = map[string]string{"t": operator}
	if code, out := rig.call(t, "t", http.MethodPost, unmanage, nil, nil); code == http.StatusForbidden {
		t.Errorf("the operator's turn unmanages a repo: %d %s", code, out)
	}
	// A user no longer a member of the token's tenant: refused outright.
	if err := rig.s.users().SetRole(ctx, alice.ID, "default", ""); err != nil {
		t.Fatal(err)
	}
	rig.tokens = map[string]string{"t": member}
	if code, _ := rig.call(t, "t", http.MethodGet, api.PathStatus, nil, nil); code != http.StatusForbidden {
		t.Errorf("a token for a user who left: %d, want 403", code)
	}
}
