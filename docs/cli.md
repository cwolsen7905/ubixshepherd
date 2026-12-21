# CLI reference

Commands that this page documents. `shepherd` with no arguments lists every command;
each is a client of the daemon's HTTP API.

## run

```sh
shepherd run status <id> [--json]
```

`run status` reports on one agent run, leading with what matters: the agent's final
report (its latest report that is not progress, with the full summary text), then a
`needs` line naming what waits on the person (open decisions the run asked and the
questions it asked that are pending or have a reply ready for it to read, or `none`;
questions already routed to another lane or waiting on the front desk are not listed), then the run's header fields
(state, agent, time, cost, commits), then the last 40 lines of its log. With `--json`
it prints the run's view as `GET /v1/runs/{id}` answers it, with `report_status`,
`report_text`, `needs_person` and `log_tail` added; the view's own fields are
unchanged.

The same report is the `run_status` MCP tool (`id`).

## feed

```sh
shepherd feed [--limit N] [--follow] [--json]
```

Prints the daemon's feed, the same items the web UI and `shepherd chat` show: the newest
`--limit` items (default 20), oldest first, one line each with its local 24-hour time, its
event (`run_started`, `commit`, `gate`, `decision_asked` and the rest) and its text. `--follow` then
prints each new item as it happens, until Ctrl-C, and reconnects if the daemon restarts.
`--json` prints each item as one line of JSON, as `GET /v1/feed` and the feed stream carry
it. It reads through the HTTP API, so it also works with `--host`, and shows only the
current tenant's items. The newest items are also the `feed_recent` MCP tool (`limit`).

## workspace

```sh
shepherd workspace rename <name|path> <new-name>
```

Renames a registered workspace without running `shepherd init` again, so the repo picker
is not shown.

- The first argument is the workspace's current name or its path (`shepherd status` lists
  both).
- The new name must be non-empty, contain no slashes, and not be used by another
  workspace. Otherwise the command refuses and says why.
- Only the name changes. The workspace's path, repos, lanes, runs and history are keyed by
  its id and stay as they are.
- The web UI follows the workspace by id, so it is unaffected.
- Anything that names the workspace by its old name needs the new one: `--workspace NAME`,
  `$SHEPHERD_WORKSPACE`, and a host's `workspace` in `hosts.yaml`. Until then a command
  fails with a "no workspace" error that lists the names that exist.

The same operation is the `workspace_rename` MCP tool (`workspace`, `name`), and the HTTP
route `POST /v1/workspaces/{id}/rename` with `{"name": "..."}` (operator token only).

## crook

```sh
shepherd crook why <id> | why run <id> | why lane <name>
shepherd crook log [--rule R] [--action A]
shepherd crook rules [--since 7d]
shepherd crook shadow [--rule R] [--since 14d] [--limit N]
shepherd crook layers [--repo R]
```

Reads of Crook's verdict log, described in [crook-why.md](crook-why.md). `rules` counts
shadow rows apart from what Shepherd did, and `shadow` lists them: see
[merge-rules.md](merge-rules.md). Every form takes `--json`. `shadow` is also the
`crook_shadow` MCP tool (`rule`, `since`). `layers` shows the effective rule files for a
repo, by layer, and is described in [crook.md](crook.md).

## lane open

```sh
shepherd lane open <name> --scope GLOB... [--repo R] [--branch B] [--item N] [--adopt]
```

`lane open` cuts a new branch from the repo's fresh `origin/<base>` and adds a worktree
for it. It refuses a name or branch that already exists, and says to use `--adopt`.

With `--adopt` the branch must already exist on origin (an open merge request's, for
example). The worktree checks it out at `origin/<branch>` with that upstream, instead of
cutting a new branch, so the agent can push review fixes to it. Everything else holds:
the scope must not overlap another open lane's, and the push rules apply. It is refused
when another open lane already holds the branch, or when a local copy of the branch
differs from origin's. Closing an adopted lane removes the worktree but never deletes
the branch, merged or not. See [lanes](lanes.md).

The `lane_open` MCP tool takes the same choice as `adopt: true`.

## cluster and worker

```sh
shepherd cluster status [--json] | route <repo|origin> [--lane L] [--agent A] [--json] | join <https URL> <code>
shepherd worker add <name> | list [--json] | revoke <name> | remove <name> | confirm <name>
```

Clustering is opt-in, described in [cluster.md](cluster.md). `cluster status` says what
this daemon is (a controller, a worker or alone), and `cluster join` enrols it as a worker
with a code from the controller. On a controller, `cluster route` says which worker a repo's
work goes to and why, and which others hold it ([cluster.md](cluster.md#which-worker));
`--worker NAME` before it names one. The `worker` subcommands run on a controller and manage
the machines that link to it. `cluster status` is also the `cluster_status` MCP tool.

`shepherd member ...` is the old name of the `worker` subcommands: it still runs them for
one release, after a note on stderr.

## group

```sh
shepherd group [list] [--json] | brief <group> [--json]
```

`group list` shows each group of repos with its repos (on a controller, its workers' repos
by origin and their open lanes), its open and running lanes, and what waits on the person.
`group brief` prints a group's approved brief with its age, and says when a draft waits for
approval. Both are read-only, and are the `group_list` and `group_brief` MCP tools.

## agents

```sh
shepherd agents [list] [--json]
shepherd agents login claude [--scope user|tenant]
shepherd agents logout claude [--scope user|tenant]
shepherd agents setup cursor
```

`agents` lists each agent CLI Shepherd can sign in on the daemon's machine (Claude Code
today) and the sign-in its work would use: one kept for you, one kept for the tenant, or
none, with the kind and when it was set, never the value. `login` reads an Anthropic API
key or a token from `claude setup-token` from standard input (asked for without echo on a
terminal) and refuses one given on the command line; `logout` forgets one. `--scope`
defaults to your own when you are signed in as a user (a browser session or `shepherd
login`), else the tenant's, which takes an admin or the operator token. The routes are
`GET /v1/agents/signin`, `POST /v1/agents/{agent}/signin` and
`POST /v1/agents/{agent}/signout`; the list is also the `agent_signins` MCP tool. See
[agent-signin.md](agent-signin.md). `setup cursor` gives Cursor Shepherd's worker tools.

## tenant

```sh
shepherd tenant list [--json]
shepherd tenant add <slug> [--name N] [--owner USER] [--json]
shepherd tenant rename <slug> --name N [--json]
shepherd tenant remove <slug> [--force] [--json]
```

The deployment's tenants, described under "Tenants and roles" in [hosted.md](hosted.md).
`list` shows the tenants you are a member of, with your role in each; the operator token
sees all of them. `add`, `rename` and `remove` need the operator token or an owner of
`default`, and are refused for anyone else. `--owner` makes an existing user the new
tenant's owner; other members are added with `shepherd user role <user> <slug> <role>`.
`rename` changes the name only, never the slug. `remove` refuses `default`, and any tenant
that holds work; a tenant with members only goes with `--force`, which takes their
memberships away. The routes behind them are `GET /v1/tenants`, `POST /v1/tenants`,
`POST /v1/tenants/{slug}/rename` and `POST /v1/tenants/{slug}/remove`.

## settings

```sh
shepherd settings show [--json]
shepherd settings import <config.yaml> [--dry-run] [--confirm] [--json]
```

The tenant's own settings in the store, described in [tenant-settings.md](tenant-settings.md).
`show` lists each value set with where it came from, `tenant` (the store) or `file`.
`import` reads a `config.yaml` on this machine and sends it to the daemon, which shows the
entries it writes, the sections it leaves to the machine, the diff and any risky lines;
`--dry-run` stops there. An import with risky lines is written only with `--confirm`, and
importing the same file again writes nothing. Both work with `--host` and `--tenant`.
