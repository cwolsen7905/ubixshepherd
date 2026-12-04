package client

import (
	"context"
	"net/http"

	"github.com/ubixsys/ubixshepherd/internal/api"
)

// AgentSignIns reads the agent sign-ins the daemon keeps for this caller and its tenant
// (GET /v1/agents/signin): kind and when, never a value.
func (c *Client) AgentSignIns(ctx context.Context) (api.AgentSignIns, error) {
	var out api.AgentSignIns
	return out, c.do(ctx, http.MethodGet, api.PathAgentSignIns, nil, &out)
}

// SignInAgent keeps a key or token for the agent (POST /v1/agents/{agent}/signin).
func (c *Client) SignInAgent(ctx context.Context, agent string, req api.SetAgentSignIn) (api.AgentSignIn, error) {
	var out api.AgentSignIn
	return out, c.do(ctx, http.MethodPost, api.PathAgentSignIn(agent), req, &out)
}

// SignOutAgent forgets the agent's sign-in (POST /v1/agents/{agent}/signout).
func (c *Client) SignOutAgent(ctx context.Context, agent string, req api.RemoveAgentSignIn) (api.AgentSignIn, error) {
	var out api.AgentSignIn
	return out, c.do(ctx, http.MethodPost, api.PathAgentSignOut(agent), req, &out)
}
