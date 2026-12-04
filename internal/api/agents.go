package api

import (
	"net/url"
	"time"
)

// Agent sign-in routes (docs/agent-signin.md): the sign-ins the daemon keeps for agent
// CLIs, for a machine where nobody can log the CLI in by hand. None of them ever answers
// a kept value.
//
//   - GET PathAgentSignIns: each agent Shepherd can sign in, with what is kept for the
//     caller and for the caller's tenant (kind and when, never the value).
//   - POST PathAgentSignIn(agent): keep a value (SetAgentSignIn). It answers the agent's
//     AgentSignIn.
//   - POST PathAgentSignOut(agent): forget one (RemoveAgentSignIn). It answers the
//     agent's AgentSignIn.
//
// A sign-in is kept for the user the request comes from (a browser session or a device
// token), or for the tenant when the request is from no user (the operator token) or
// asks for scope tenant, which takes an admin of the tenant. Another tenant never reads
// or uses it.
const PathAgentSignIns = "/v1/agents/signin"

// PathAgentSignIn is POST /v1/agents/{agent}/signin.
func PathAgentSignIn(agent string) string { return "/v1/agents/" + url.PathEscape(agent) + "/signin" }

// PathAgentSignOut is POST /v1/agents/{agent}/signout.
func PathAgentSignOut(agent string) string {
	return "/v1/agents/" + url.PathEscape(agent) + "/signout"
}

// SignInState is what is kept for one scope: its kind (agentauth.KindAPIKey or
// KindOAuthToken) and when it was set. Never the value.
type SignInState struct {
	Kind string    `json:"kind"`
	Set  time.Time `json:"set"`
}

// AgentSignIn is one agent CLI's sign-in as the caller may see it.
type AgentSignIn struct {
	Agent string `json:"agent"`
	Label string `json:"label"`
	// Kinds are the kinds the agent takes, each in words.
	Kinds map[string]string `json:"kinds"`
	// User is what is kept for the caller, Tenant what is kept for the caller's tenant;
	// each absent when nothing is. A run or desk turn for the caller uses User, else
	// Tenant; one Shepherd starts on its own uses Tenant.
	User   *SignInState `json:"user,omitempty"`
	Tenant *SignInState `json:"tenant,omitempty"`
	// ForUser says the caller is a user, so a sign-in can be kept for them; CanTenant
	// that they may set or remove the tenant's.
	ForUser   bool `json:"for_user"`
	CanTenant bool `json:"can_tenant"`
	// Machine names the daemon's machine, where the agent CLI runs.
	Machine string `json:"machine"`
}

// AgentSignIns answers GET PathAgentSignIns.
type AgentSignIns struct {
	Agents []AgentSignIn `json:"agents"`
}

// SetAgentSignIn is the body of POST PathAgentSignIn. Value is the key or token,
// whose kind the daemon tells from its prefix. Scope is "user" or "tenant"; empty is the
// caller's own when they are a user, else the tenant's.
type SetAgentSignIn struct {
	Value string `json:"value"`
	Scope string `json:"scope,omitempty"`
}

// RemoveAgentSignIn is the body of POST PathAgentSignOut; Scope as in SetAgentSignIn.
type RemoveAgentSignIn struct {
	Scope string `json:"scope,omitempty"`
}
