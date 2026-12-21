package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/client"
)

// On a controller the person's repos live on its workers, and the controller has no
// checkouts of its own. A tool that reads or acts on a repo, its lanes or its runs goes to
// the worker that holds the repo: the one named by the call's worker argument, else the
// one the controller's route answers for the repo (GET /v1/cluster/route, as the web UI
// opens a lane): a lane's own worker for the lane's work, else the tenant's primary
// worker for the repo, else the one that fetched it last. The answer names the worker,
// and the others that hold the repo, so the desk can say so and the person can choose
// another. The command is the same CLI command, run through the worker (--worker).

// toolRoute names the arguments of a tool that say which repo and lane a call is about.
// A tool with neither (a run's id) goes to a worker only when the call names one.
type toolRoute struct {
	repo, lane string
	// read says the tool changes nothing: a lane the controller has not stored may be
	// looked for by the repo alone. A tool that acts never guesses a lane's worker.
	read bool
}

// toolRoutes are the tools a call may send to a worker, each with the arguments that
// route it. A tool not listed always runs on the daemon the desk talks to: the next-up
// list, topics, questions and the desk's own records live on the controller, and so do
// the model rules (models_list), which the controller sends with each action.
var toolRoutes = map[string]toolRoute{
	"lane_list":       {repo: "repo"},
	"lane_open":       {repo: "repo"},
	"lane_close":      {repo: "repo", lane: "name"},
	"lane_ship":       {repo: "repo", lane: "name"},
	"lane_widen":      {repo: "repo", lane: "name"},
	"lane_narrow":     {repo: "repo", lane: "name"},
	"lane_run":        {repo: "repo", lane: "lane"},
	"lane_diff":       {repo: "repo", lane: "name", read: true},
	"repo_files":      {repo: "repo", lane: "lane", read: true},
	"repo_cat":        {repo: "repo", lane: "lane", read: true},
	"repo_search":     {repo: "repo", lane: "lane", read: true},
	"run_list":        {},
	"run_status":      {},
	"run_continue":    {},
	"run_stop":        {},
	"run_why":         {},
	"decision_list":   {},
	"decision_answer": {},
	"request_list":    {},
	"request_close":   {},
}

var propWorker = map[string]any{"type": "string", "description": "On a controller (a hosted Shepherd whose repos live on linked workers): the worker to read or act on, by name, as cluster_status lists it. Omit it when you name a repo: Shepherd sends the call to the lane's own worker, else the tenant's primary worker for the repo, else the one that fetched it last, and the answer names it. Name it when the person chose another worker, and for a run, decision or request id, which is the worker's own."}

// withRoutes gives each routed tool its worker argument and its route.
func withRoutes(tools []mcpTool) []mcpTool {
	for i, t := range tools {
		r, ok := toolRoutes[t.Name]
		if !ok {
			continue
		}
		props, _ := t.InputSchema["properties"].(map[string]any)
		if props == nil {
			continue
		}
		props["worker"] = propWorker
		tools[i].route = &r
	}
	return tools
}

// routeTool decides where a call runs. On a daemon that is no controller, or for a call
// that names neither a worker nor a repo, it runs where it is. Else it returns the env
// that runs the command through the worker, the arguments with the repo as the worker
// names it, and a line saying which worker, why, and which others hold the repo. An
// error (no worker has the repo, or the lane's worker is offline) is the desk's to relay.
func routeTool(ctx context.Context, env Env, t mcpTool, a map[string]any) (Env, map[string]any, string, error) {
	if t.route == nil || env.Worker != "" {
		return env, a, "", nil
	}
	worker := str(a, "worker")
	repo, lane := "", ""
	if t.route.repo != "" {
		repo = str(a, t.route.repo)
	}
	if t.route.lane != "" {
		lane = str(a, t.route.lane)
	}
	if t.Name == "lane_open" {
		lane = "" // the lane is new: no worker has it yet
	}
	if worker == "" && repo == "" {
		return env, a, "", nil
	}
	c, err := dial(ctx, env)
	if err != nil {
		return env, a, "", err
	}
	cl, err := c.Cluster(ctx)
	if err != nil || cl.Role != api.RoleController {
		if worker != "" {
			return env, a, "", fmt.Errorf("worker %s: this daemon is not a controller, so its repos are its own; call it without worker", worker)
		}
		return env, a, "", nil
	}
	rt := api.WorkerRoute{Worker: worker, Why: "the worker named"}
	if repo != "" {
		q := client.RouteQuery{Repo: repo, Lane: lane, Worker: worker}
		got, err := c.Route(ctx, q)
		if err != nil && lane != "" && worker == "" && t.route.read && statusOf(err) == http.StatusNotFound {
			// The controller has not stored the lane (it learns a worker's lanes from its
			// waiting frames): for this read-only tool, route by the repo alone.
			q.Lane = ""
			got, err = c.Route(ctx, q)
		}
		switch {
		case err == nil:
			rt = got
			if worker != "" {
				rt.Why = "the worker named"
			}
		case worker == "" && statusOf(err) == http.StatusNotFound && hasLocalRepo(ctx, c, repo):
			return env, a, "", nil // a repo of the controller's own workspace
		default:
			return env, a, "", fmt.Errorf("%s (the repo's worker, from the controller's route)", trimDaemon(err))
		}
	}
	b := maps.Clone(a)
	delete(b, "worker")
	if rt.Repo != "" && t.route.repo != "" {
		b[t.route.repo] = rt.Repo
	}
	env.Worker, env.workerScope, env.Cwd = rt.Worker, [2]string{}, client.RemoteCwd
	env.actKey = actKey(globals{})
	note := "on worker " + rt.Worker
	if rt.Repo != "" {
		note += ", repo " + rt.Repo
		if rt.Origin != "" {
			note += " (" + rt.Origin + ")"
		}
	}
	if rt.Why != "" {
		note += ": " + rt.Why
	}
	if len(rt.Others) > 0 {
		note += "; also on " + strings.Join(rt.Others, ", ") + " (pass worker to use another)"
	}
	return env, b, note, nil
}

// statusOf is the daemon's status code for a refusal, 0 for any other error.
func statusOf(err error) int {
	var se *client.StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	return 0
}

func trimDaemon(err error) string {
	msg := err.Error()
	const p = "daemon: "
	if len(msg) > len(p) && msg[:len(p)] == p {
		return msg[len(p):]
	}
	return msg
}

// hasLocalRepo says the daemon itself manages a repo of that name.
func hasLocalRepo(ctx context.Context, c *client.Client, name string) bool {
	all, err := c.Workspaces(ctx)
	if err != nil {
		return false
	}
	for _, w := range all {
		for _, r := range w.Repos {
			if r.Name == name {
				return true
			}
		}
	}
	return false
}
