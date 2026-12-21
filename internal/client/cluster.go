package client

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
)

// Cluster reads what this daemon is in a cluster (GET /v1/cluster).
func (c *Client) Cluster(ctx context.Context) (api.Cluster, error) {
	var out api.Cluster
	return out, c.do(ctx, http.MethodGet, api.PathCluster, nil, &out)
}

// WorkerAdd names a worker on a controller and returns its one-time enrolment code.
func (c *Client) WorkerAdd(ctx context.Context, req api.WorkerAdd) (api.WorkerCode, error) {
	var out api.WorkerCode
	return out, c.do(ctx, http.MethodPost, api.PathClusterWorkers, req, &out)
}

// RouteWorker asks a controller which worker serves the repo with this origin for the
// caller (GET /v1/cluster/route): pinned names a lane's own worker, agent the agent the
// run needs; either may be empty.
func (c *Client) RouteWorker(ctx context.Context, origin, agent, pinned string) (api.WorkerRoute, error) {
	q := url.Values{"origin": {origin}}
	if agent != "" {
		q.Set("agent", agent)
	}
	if pinned != "" {
		q.Set("worker", pinned)
	}
	var out api.WorkerRoute
	return out, c.do(ctx, http.MethodGet, api.PathClusterRoute+"?"+q.Encode(), nil, &out)
}

// RouteQuery asks which worker serves a repo (GET /v1/cluster/route): Repo is its origin
// in any form, or its name on a worker; Lane a lane of it the controller has stored;
// Worker a pinned worker; Agent the agent a run needs.
type RouteQuery struct {
	Repo, Lane, Worker, Agent string
}

// Route answers a RouteQuery.
func (c *Client) Route(ctx context.Context, rq RouteQuery) (api.WorkerRoute, error) {
	q := url.Values{"origin": {rq.Repo}}
	for k, v := range map[string]string{"lane": rq.Lane, "worker": rq.Worker, "agent": rq.Agent} {
		if v != "" {
			q.Set(k, v)
		}
	}
	var out api.WorkerRoute
	return out, c.do(ctx, http.MethodGet, api.PathClusterRoute+"?"+q.Encode(), nil, &out)
}

// WorkerAct revokes, removes or confirms a worker (act is "revoke", "remove" or "confirm").
func (c *Client) WorkerAct(ctx context.Context, name, act string) error {
	var ok struct{}
	return c.do(ctx, http.MethodPost, api.PathClusterWorkers+"/"+url.PathEscape(name)+"/"+act, nil, &ok)
}

// ClusterJoin has this daemon enrol with the controller at controllerURL using a code
// from `shepherd worker add`.
func (c *Client) ClusterJoin(ctx context.Context, controllerURL, code string) (api.ClusterJoined, error) {
	var out api.ClusterJoined
	return out, c.do(ctx, http.MethodPost, api.PathClusterJoin, api.ClusterJoin{URL: controllerURL, Code: code}, &out)
}

// ReadWorker reads a worker's own API through a controller's link to it (GET
// /v1/cluster/workers/{name}/read/{path}): path is the worker's, such as
// "/v1/lanes?workspace_id=1". The answer says whether it is live or stale; a worker that
// is offline with no last answer, or that refused the read, is an error.
func (c *Client) ReadWorker(ctx context.Context, name, path string) (api.WorkerRead, error) {
	var out api.WorkerRead
	p := api.PathClusterWorkers + "/" + url.PathEscape(name) + api.WorkerReadSuffix + strings.TrimPrefix(path, "/v1/")
	return out, c.do(ctx, http.MethodGet, p, nil, &out)
}
