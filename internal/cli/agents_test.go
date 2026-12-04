package cli

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// `shepherd agents login claude` reads the token from standard input, never the command
// line; `shepherd agents` shows its kind and when, never the value; logout forgets it.
// The operator token, which is no user, keeps the tenant's.
func TestAgentsLoginLogout(t *testing.T) {
	const tok = "sk-ant-oat01-fromstdinfromstdinfromstdin-1"
	h := newHarness(t, tok+"\n", false)
	h.srv.Home = h.env.Layout.Home
	if code := h.run("agents"); code != 0 || !strings.Contains(h.out.String(), "no sign-in kept by Shepherd") {
		t.Fatalf("agents: %d %q %q", code, h.out, h.err)
	}
	if code := h.run("agents", "login", "claude", tok); code == 0 || !strings.Contains(h.err.String(), "never the command line") {
		t.Errorf("a token on the command line was taken: %d %q", code, h.err)
	}
	if code := h.run("agents", "login", "claude"); code != 0 {
		t.Fatalf("login: %d %q", code, h.err)
	}
	if out := h.out.String(); !strings.Contains(out, "signed in for the tenant (token from claude setup-token, set ") || strings.Contains(out, tok) {
		t.Errorf("login said %q", out)
	}
	set, _, err := h.srv.AgentEnv(context.Background(), "claude", store.DefaultTenantID, 0)
	if err != nil || !slices.Equal(set, []string{"CLAUDE_CODE_OAUTH_TOKEN=" + tok}) {
		t.Errorf("kept: %v %v", set, err)
	}
	if code := h.run("agents", "--json"); code != 0 || strings.Contains(h.out.String(), tok) {
		t.Fatalf("agents --json: %d %q", code, h.out)
	}
	var l api.AgentSignIns
	if err := json.Unmarshal(h.out.Bytes(), &l); err != nil || len(l.Agents) != 1 || l.Agents[0].Tenant == nil || l.Agents[0].Tenant.Kind != "oauth_token" {
		t.Errorf("agents --json: %s %v", h.out, err)
	}
	if code := h.run("agents", "login", "claude", "--scope", "user"); code == 0 {
		t.Error("the operator token kept a user's sign-in")
	}
	if code := h.run("agents", "logout", "claude"); code != 0 || !strings.Contains(h.out.String(), "no sign-in kept") {
		t.Errorf("logout: %d %q %q", code, h.out, h.err)
	}
	if set, _, _ := h.srv.AgentEnv(context.Background(), "claude", store.DefaultTenantID, 0); set != nil {
		t.Errorf("after logout: %v", set)
	}
	if code := h.run("agents", "login", "copilot"); code == 0 {
		t.Error("an agent Shepherd cannot sign in was taken")
	}
}

// agent_signins is status only: the kind and when, never the value, and the MCP tools
// have no way to set or remove one.
func TestMCPAgentSignIns(t *testing.T) {
	const tok = "sk-ant-api03-mcpmcpmcpmcpmcpmcpmcpmcp-0003"
	h := newHarness(t, tok+"\n", false)
	h.srv.Home = h.env.Layout.Home
	if code := h.run("agents", "login", "claude"); code != 0 {
		t.Fatalf("login: %d %q", code, h.err)
	}
	resps := mcpExchange(t, h.env, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agent_signins","arguments":{}}}`)
	text, isErr := toolText(t, resps[0])
	if isErr || !strings.Contains(text, "signed in for the tenant (API key, set ") || strings.Contains(text, tok) {
		t.Errorf("agent_signins: %v %s", isErr, text)
	}
	for _, tl := range append(mcpTools(), workerTools()...) {
		if strings.Contains(tl.Name, "signin") && tl.Name != "agent_signins" {
			t.Errorf("tool %s may change a sign-in", tl.Name)
		}
	}
}

// A value that is not a key or token is refused before the daemon is asked.
func TestAgentsLoginRefusesABadValue(t *testing.T) {
	h := newHarness(t, "hunter2hunter2hunter2hunter2\n", false)
	h.srv.Home = h.env.Layout.Home
	if code := h.run("agents", "login", "claude"); code == 0 || strings.Contains(h.err.String(), "hunter2") {
		t.Errorf("login: %d %q", code, h.err)
	}
}
