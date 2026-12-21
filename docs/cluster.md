# Cluster: workers linked to a controller

Clustering is opt-in. A daemon with no `cluster:` section in its config, that has never run
`shepherd cluster join`, never dials anywhere: it is a complete, independent Shepherd. That
is the normal way to use Shepherd as a tool, and nothing on this page is needed for it.

When you do want it, one Shepherd daemon can be the **controller**, and daemons on other
machines (a work laptop, a home laptop) can be its **workers**. A worker dials out to the
controller over HTTPS and holds one connection open. The controller never dials a worker, so
a laptop behind NAT, a VPN or a work network that allows only outbound HTTPS works.

The controller lists its workers, whether each is connected, which tenant each is in, and
the repos and agent CLIs each one reports, and it reads a worker's lanes, runs, decisions
and requests through the link ([Reading a worker](#reading-a-worker)) and acts on them:
opens a lane, starts, continues and stops a run, answers a decision or a question, closes
a request ([Acting on a worker](#acting-on-a-worker)). Each worker stays the home of its
own lanes: they, their worktrees and runs stay in the worker's daemon, and the run happens
there. While a worker is linked, its events come up the link too: its decisions and requests wait
on you at the controller ([A worker's events at the controller](#a-workers-events-at-the-controller)),
and the web UI shows and drives a worker's work ([In the web UI](#in-the-web-ui)).

## What you need

- A controller: a daemon in hosted mode (`daemon.public`, see [hosted.md](hosted.md)) with
  `cluster.role: controller`. Its public address must pass a long-lived WebSocket: an
  ingress or load balancer timeout of an hour or more, or WebSocket-aware defaults.
- A worker: any daemon. It needs outbound HTTPS to the controller's public address and
  nothing else.

## Set it up

On the controller, set the role in `config.yaml` and reload (`shepherd daemon reload`):

```yaml
daemon:
  public: { ... }     # hosted mode, as in hosted.md
cluster:
  role: controller
```

Name the machine, on the controller (or with `--host`, or with `kubectl exec` in a pod):

```
$ shepherd worker add work
sunny-acorn-...-eight-words

This code enrols one machine as "work", once, until 14:05.
```

The code is eight words from the EFF short wordlist, lowercase, joined by `-`: about 81 bits.
It works once and ends after five minutes. Settings, Workers in the web UI does the same.

On the worker:

```
$ shepherd cluster join https://shepherd.example.com sunny-acorn-...-eight-words
joined https://shepherd.example.com as work; the daemon is linking now
```

The daemon trades the code for a **link credential** and keeps it in its Shepherd home
(`cluster-link.json`, readable by its owner only), never in the config. It starts linking
at once. `cluster.controller` in the config is optional: set it to the controller's address
to say which controller this daemon belongs to. If it names a different controller than the
credential is for, the daemon does not link and says why. Deleting `cluster-link.json` makes
the daemon independent again.

## See it

```
$ shepherd cluster status
controller 6f1c2e0a-...
  work         online since 09:12 (2h ago)  v0.9.0  api 1  1 running, 2 waiting  tenant default  id 3a9d...
               agents  claude, copilot
               repos   github.com/example/lib as lib
                       gitlab.example.com/group/app as app
  home         offline, last seen 2d ago  tenant default  id 71be...
```

`--json` gives the same as `GET /v1/cluster`: `role` is `controller`, `worker` or `alone`,
and a controller lists `workers`. Each worker has its `tenant` (the slug), and, while it is
online, `repos` (each an `origin` and the worker's `name` for it) and `agents`, and its
`history`: its recent links (`linked`, with the version) and drops (`dropped`, with why),
newest first, at most 20. The controller keeps the history in memory only: it starts
empty when the controller starts, and a worker removed or added again starts afresh. On a worker
the command shows the link: its state (`connected`, `connecting`, `waiting to retry`,
`refused`), its tenant, since when, why the last try failed and when the next one is. The
desk answers "is my work laptop connected" and "which machine has this repo" with the
`cluster_status` MCP tool. In the web UI, **Workers** lists the workers on a controller and
gives each a page, Settings, Workers adds and removes them, and the Board, Groups, Runs
and Inbox show the work on them ([In the web UI](#in-the-web-ui)).

## What a worker reports

A worker reports what it has, so the controller knows which machine can work on what:

- **Repos**: each managed repo with an origin remote, by origin, with the worker's own name
  for it. The origin is normalised to host and path, lowercase, without `.git`, a user or a
  port, so `git@gitlab.example.com:group/app.git` and `https://gitlab.example.com/group/app`
  are one repo. A repo with no remote is left out, since it cannot be matched to another
  machine's.
- **Agents**: the agent CLIs the worker can start (`claude`, `copilot`, `cursor`,
  `opencode`), found the way a run finds them, on the daemon's PATH.

The worker sends both in a `repos` frame once it has accepted the controller's hello, then
checks them again at each status (every 20 seconds) and sends another when either changed,
so a repo added on a worker shows at the controller within one status interval. If the
worker cannot read its own repos, it sends nothing and the last report stands. A report
carries at most 500 repos and 48 KiB of them, so a frame always fits the link's 64 KiB read
limit; any more are counted, and the status says how many were left out. The controller keeps the report in memory with
the link: it is live, gone when the link drops, and never stored. A worker from before the
report sends none; the controller still links it and lists it as not reporting.

## Reading a worker

The controller reads a worker's own API through its link, so you see the worker's lanes
and runs at the controller's address while the work stays on the worker:

```
GET /v1/cluster/workers/work/read/lanes?workspace_id=1&repo_id=2
```

is the worker's own `GET /v1/lanes?workspace_id=1&repo_id=2`: everything after `read/`
is the worker's path under `/v1/`, with the query as it is. The ids are the worker's.
A worker serves only these reads over its link, and refuses anything else with 403,
whatever the controller asks:

| Read | The worker's route |
|---|---|
| Workspaces, to find a repo's ids | `GET /v1/workspaces` |
| Repos of a workspace | `GET /v1/repos?workspace_id=` |
| Lanes, of a repo with `repo_id` | `GET /v1/lanes?workspace_id=&repo_id=` |
| A lane's diff against its base, secrets masked | `GET /v1/lanes/{id}/diff` |
| A path's workspace, repo and lane | `GET /v1/resolve?path=` |
| Runs, of a lane with `lane_id` | `GET /v1/runs` |
| One run | `GET /v1/runs/{id}` |
| A run's log, redacted as always | `GET /v1/runs/{id}/log` |
| A run's events (its report) and why it failed | `GET /v1/runs/{id}/events`, `GET /v1/runs/{id}/diagnoses` |
| Decisions, each naming its repo | `GET /v1/decisions` |
| Requests, each naming its repo | `GET /v1/requests` |
| Which agent CLIs Shepherd keeps a sign-in for, by kind and when, never a value | `GET /v1/agents/signin` |
| A directory of a repo, read-only ([repo-files.md](repo-files.md)) | `GET /v1/repos/{id}/files?path=&ref=&lane=` |
| A file of a repo, or a part of one, read-only | `GET /v1/repos/{id}/file?path=&ref=&lane=&offset=&limit=&max=` |
| A search of a repo's text files, read-only | `GET /v1/repos/{id}/search?q=&path=&ref=&lane=` |
| The commits that touched a path, the last commit of each entry of a directory, and the branches and tags, read-only | `GET /v1/repos/{id}/commits?path=&max=`, `GET /v1/repos/{id}/last-commits?path=`, `GET /v1/repos/{id}/refs` |

A worker of an older version does not serve the last three: it answers 403, and the web UI
says the worker's version does not report them.

The answer is the worker's, wrapped with how fresh it is:

```json
{"worker": "work", "online": true, "status": 200, "body": [ ... ], "as_of": "2026-11-28T14:05:00Z", "age_seconds": 0}
```

| The worker is | The answer |
|---|---|
| Online | Its answer: `status` and `body` as the worker gave them, and the same HTTP status |
| Offline, and the controller has read the same thing before | `200`, the last answer, with `stale: true`, `as_of`, `age_seconds`, `offline_since` and a `note` such as "work is offline since 2026-11-28T14:05:00Z; this is its last answer, from ..." |
| Offline, and never read this | `503` at once, with "work is offline since ..." (or "has never linked") |
| Online, but from before reads | `200` with `unsupported: true` and a `note` naming its version: not an error |
| Too slow | `504` after 10 seconds; the worker gives the read up at the same deadline |

The last answers are kept in the controller's memory, up to 200 and 8 MiB per worker, and forgotten
when the worker is revoked or removed or the controller restarts. A worker is read only in
the tenant it is in: a caller in another tenant gets the same 404 as for a worker that does
not exist. The desk and the browser may call it, and a user needs at least the viewer role
in the tenant.

On the worker, a read runs as the link principal: Shepherd itself in the worker's default
tenant, with a viewer's rights, so its role rules refuse every write even if its list
allowed one. Its own desk, operator token and config are untouched.

## Acting on a worker

An action is the worker's own POST, sent through the link as the person who asked:

```
POST /v1/cluster/workers/work/act/runs
Idempotency-Key: 6f1c...
{"lane_id": 4, "agent": "claude", "prompt": "fix the flaky test"}
```

is the worker's own `POST /v1/runs` with that body, and the run starts on the worker. The
answer is wrapped as a read's is, never stale. A worker takes only these actions, and
refuses anything else with 403, whatever the controller asks:

| Action | The worker's route |
|---|---|
| Open a lane | `POST /v1/lanes` |
| Close a lane (`force` to close one not yet merged) | `POST /v1/lanes/{id}/close` |
| Ship a lane: the repo's gate, the push and the merge request, as `shepherd lane ship` | `POST /v1/lanes/{id}/ship` |
| Widen a lane's scope on the person's answered decision, as `shepherd lane widen` | `POST /v1/lanes/{id}/widen` |
| Narrow a lane's own scope, as `shepherd lane narrow` | `POST /v1/lanes/{id}/narrow` |
| Start a run, or continue one (`continue`) | `POST /v1/runs` |
| Stop a run | `POST /v1/runs/{id}/stop` |
| Answer a decision | `POST /v1/decisions/{id}/answer` |
| Answer a desk question | `POST /v1/questions/{id}/answer` |
| Close a request | `POST /v1/requests/{id}/close` |

| The worker is | The answer |
|---|---|
| Online | Its answer: `status` and `body`, and the same HTTP status |
| Offline | `503` at once: "work is offline since ...: the action was not sent, and is not queued" |
| Online, but from before actions | `501` with `unsupported: true` and a `note` naming its version |
| Too slow | `504` after 10 seconds: the worker may still have done it, so send it again with the same key to get its answer |

- **Who acts.** The call carries the person's name at the controller, their role in the
  tenant there, and whether a person asked or the controller's desk did on its own. On the
  worker the action is taken in its default tenant with that role capped at member: an
  owner or admin at the controller, or its operator token, is a member on the worker, and
  a viewer stays a viewer, so its role rules refuse a viewer's action again. At the
  controller the route needs a member already. Answering a decision or a question is the
  person's: a desk turn the person did not start is refused on the worker, as it is on
  the worker's own desk. So is widening a lane's scope, which also cites a decision the
  person answered on that lane. The operator's free `lane scope` is not an action.
- **Whose profile.** When the tenant keeps settings in the controller's store, each
  action carries the tenant's repo profiles for the worker's repos, and the worker runs on
  them capped by its own config: never more autonomy or a looser permission mode than its
  config allows. See [tenant-settings.md](tenant-settings.md#runs-on-a-worker).
- **Crook records the person.** The worker's verdicts for an action name the person in
  their facts, as `controller_user` (empty for the controller's operator). The action acts
  for none of the worker's own users, even one with the same name, so it borrows nothing
  of theirs; a run it starts is started by Shepherd on the worker.
- **Once per key.** The `Idempotency-Key` header names an action. The worker keeps each
  key's answer in memory for 10 minutes: the same key again returns the first answer and
  does nothing, and the same key for a different action is refused with 409. Without the
  header the controller makes one up, and the answer's `Idempotency-Key` header says it.
  An action the worker has started is finished even past its deadline, so a retry after a
  timeout gets its answer rather than doing it twice. A key keeps an answer the action's
  handler completed, whatever its status. A failure of the link's own before the handler
  ran (the worker's API not up yet, no token) is not kept, so a retry with the key does the
  action. A handler that runs out of its own time partway may have acted: its key keeps
  `504` "whether it took effect is unknown" and never runs it again, so check the lane or
  run before acting with a new key. That time is a minute, except for a ship, which runs
  the repo's gate first and has 25 minutes; its answer comes back through a retry with
  its key, which waits for it rather than shipping again. A key is kept while its action
  runs, however long, and for 10 minutes after. When 2000 keys are held and none has
  finished, a new action is answered `503` until one does. Keys are not kept across a worker's
  restart: a restart ends the runs an action would have touched, and a retry then is a new
  action the person can see the outcome of.
- **A body is at most 48 KiB**, so a call always fits the worker's 64 KiB frame limit.

### Which worker

`GET /v1/cluster/route?origin=<a repo>&agent=<agent>&worker=<a worker>&lane=<a lane>`
says which worker serves a repo for the caller, with why, the worker's own name for the
repo (`repo`), its normalised origin, and the other workers that could. `origin` is the
repo's remote in any form (the SSH and HTTPS forms are one repo), or its name on a worker
(`app`, or the origin's last segment) when that names one repo in the tenant. A lane's work
goes to the lane's worker; anything else (a new lane, a read of a base branch or tag) goes
to one chosen in this order:

0. With `lane=<name>`, the worker the controller has stored that lane on: 404 when no
   worker in the tenant has it, 409 when more than one does or its worker is offline.
1. With `worker`, that worker: a lane stays on the worker that opened it, so if that
   worker is offline or no longer has the repo, the answer is `409`, not another worker.
2. Else the tenant's **primary worker** for the repo, while it is online with the repo
   and the agent: `repos.<name>.primary_worker`, where the name is the worker's name for
   the repo or its origin, else `cluster.primary_worker`. Both are tenant settings
   ([tenant-settings.md](tenant-settings.md)).
3. Else the online worker that fetched the repo last: each worker reports when it last
   fetched each repo (its `FETCH_HEAD`) with its repos.
4. Else the caller's own worker, when it is online with the repo and the agent.
5. Else the first online worker in the tenant, by name, with the repo and the agent.

The front desk's tools use the same route: see [desk.md](desk.md#on-a-controller).

A worker is someone's own by its **owner**: the user who added it, or the one named with
`shepherd worker add <name> --owner USER` (`"owner"` in the HTTP body). A worker added with
the operator token is nobody's. Settings and `shepherd cluster status --json` show it.

With `for=read`, the answer also gives when the chosen worker last fetched the repo
(`fetched`) and every online worker holding it (`candidates`), for a page that reads the
repo's files ([repo-files.md](repo-files.md#which-worker)).

### The controller runs no agent for a worker's repo

When an online worker in the caller's tenant reports a repo, the controller refuses to
start a run of its own in a lane of that repo (`409`, naming the worker and how to start
it there). Opening a lane there is not refused, since it starts nothing. It also refuses
one in a repo a stored lane of a worker names, even while that worker is offline. With
neither, the controller runs as before.

### From the command line

`--worker NAME`, before the command, sends every request of that command line through
the controller's worker: reads to its `read` route, anything else to its `act` route, with
the worker's own answers handed back. With it, `--workspace` and `--repo` stand for the
current directory, as they do with `--host`, since the worker's paths are not this
machine's:

```
$ shepherd --host https://shepherd.example.com --worker work --workspace ws --repo app \
    lane run feat-x --agent claude "fix the flaky test"
$ shepherd --worker work decision answer 12 "use the second option"
$ shepherd --worker work --workspace ws --repo app lane ship feat-x
$ shepherd --worker work --workspace ws --repo app lane close feat-x
```

Each command line names its actions with a key: `--idempotency-key K` before the command,
or `$SHEPHERD_IDEMPOTENCY_KEY`, else a new one. Its first action is sent as `K.1`, the
next `K.2`, and so on. When an action times out, the error gives the key and the exact
command to run again with it, which does each action at most once:

```
shepherd: daemon: work did not answer in time, and may have done it (key 3f9a01c2b7d4e865.1). Run it again with the same key, which does it at most once:
  shepherd --idempotency-key 3f9a01c2b7d4e865 --worker work lane run feat-x --agent claude 'fix the flaky test'
```

A command that needs something off the worker's lists says so with the worker's 403. A
read of an offline worker answers with its last answer, without saying it is stale; read
the route itself for `stale` and its age.

## A worker's events at the controller

While it is linked, a worker sends up what happens on it, and the controller files it in
the worker's tenant:

| What | Where it goes at the controller |
|---|---|
| Run outcomes (passed, failed, ended, interrupted, out of quota), decisions and their answers, requests (asked, needing routing, replied, failed), gate results, lanes opened and closed | The tenant's feed and its stream, once each, as "on work: <the worker's text>". These items point at no controller row |
| The worker's open decisions, and its requests that need routing | Waiting on you (`GET /v1/waiting`), within about a second, with `worker` set, its ids (lane, run, decision, request) the worker's, and a stable id prefixed with the worker's name (`work:D12`). Answer one with `POST /v1/cluster/workers/work/act/decisions/12/answer` |
| The worker's open lanes, by id, name and repo origin | The store: `GET /v1/cluster` lists each worker's `lanes`, and they stay while it is offline |

- **Once each.** The controller files a feed item once, by the worker, the source of its
  ids (its daemon id and feed epoch) and the item's own id. Its hello says how far it has
  filed from that source (`feed_after`), and the worker sends what came after. So a
  reconnect files nothing twice, and files what was made while the link was down. The first
  link starts from then: nothing from before it is sent.
- **A worker's store restored or replaced.** A new store has a new feed epoch. A worker
  whose feed ids are behind the controller's cursor starts a new epoch itself. Either way
  its new items are filed, not taken for ones filed before. A reinstalled worker has a new
  daemon id, and starts fresh the same way.
- **While linked only.** Waiting items live with the link: when it drops, they leave
  Waiting on you. Buffering beyond the worker's own feed, and a replay shown as one block,
  are not here yet.
- **Within the link's limits.** Every events and waiting frame is at most 48 KiB as JSON,
  under the 64 KiB a worker reads. An events frame carries at most 50 items and leaves the
  rest to the next frame. A waiting frame carries at most 100 items and 300 lanes, each text
  cut to 600 bytes and each lane name and origin to 200, and leaves out trailing items and
  lanes to fit. `GET /v1/cluster` shows how many as `waiting_truncated` and
  `lanes_truncated`.
- **Tenants.** A worker's events are filed in its own tenant and read only there: another
  tenant's feed, stream, Waiting on you, desk and routes show none of them.
- **Older peers.** A worker and a controller each name the capability `events`. A worker
  that does not name it is not filed from, and a controller that does not name it is sent
  nothing.

## In the web UI

On a controller, the web UI shows and drives the work on each worker that is online, or
offline with answers the controller still holds. It reads each worker through `/read/` and
acts through `/act/`, so the work stays on the worker while you use the controller's
address.

| View | What a worker adds |
|---|---|
| Board | **On workers**: each worker's open lanes, with the latest run and how many of its decisions wait on you, under the group its repo's origin is in ([web-groups.md](web-groups.md#groups-on-a-controller)) |
| Groups | **Repos on workers**: each worker's repos by origin; select one to open a lane in it. Each group also lists the worker repos and lanes its members match by origin |
| Runs | **Runs on workers**: each worker's newest runs |
| Inbox | A worker's open decisions and its requests that no rule could route, as the controller's `GET /v1/waiting` lists them, under **Answer** with the controller's own |
| Workers | A row per worker: online or offline (since when, or last seen), its version, open lanes, runs going, items waiting on you, and what its runs started today cost (from its newest 100 runs read through the link, with `+` when the day may hold more). Selecting one opens its summary in the side panel, with its recent links; **Open as page** is its page |
| A worker's page (`#/workers/<name>`) | Its link and the links and drops the controller kept, its version with "update available" when older than the controller's, what runs there now (agent, model, lane, time, cost), its open lanes under the group each one's origin is in, its recent runs with outcome and cost (each opens its log), what waits on you there (answered in place), the repos it holds and their group, its agent CLIs and whether each is signed in, how many lanes and waiting items its last waiting frame left out, and Revoke and Remove behind a confirm |
| Settings, Workers | Each worker's state, version, owner, tenant and daemon id, with a link to its page; adding a worker takes an owner and shows its code with the whole `shepherd cluster join` command to copy; Revoke and Remove ask first |

- **Each item names its worker.** A chip with the worker's name sits on every row and
  page. While a worker is offline and the row is the controller's last answer, the chip
  says `offline, last seen 5m ago`.
- **Ids are per daemon.** Lane 4 on the controller and lane 4 on `work` are two lanes: a
  worker's item opens in the side panel as `open=lane:4@work`, and its pages are
  `#/workers/work/lanes/4` and `#/workers/work/runs/9/log`.
- **Opening a lane** asks `GET /v1/cluster/route` with the repo's origin and the agent,
  then opens the lane on the worker it answers, which may be another than the one whose
  repo you selected (your own first). A first task, when given, starts the lane's run in
  the same action.
- **On a lane** you start a run, continue the latest one, or stop the one going (after a
  confirm), answer its decisions and close its requests. You ship the lane (the worker's
  gate, push and merge request), and close it after a confirm that can force a close of
  work that is not merged. Each goes to the lane's own worker. Starting and continuing
  ask the route first: by the lane's name (`lane=`) when the controller has stored the
  lane, else by its worker (`worker=`). A lane whose worker is offline or lost the repo,
  or whose name the controller has on another worker, is refused with the route's `409`
  and nothing is sent.
- **Every action has an `Idempotency-Key`**, made when you first try it and kept for its
  retries. Opening a lane with a first task sends `K.1` and `K.2`, as the CLI does. An
  answer that is not a success says why in words: `503` not sent (offline, not queued),
  `501` not supported by the worker's version, `409` refused, and `504` no answer in time
  with **Try again**, which sends it with the same key, so it is done at most once.
  Changing what you asked makes it a new action with a new key.
- **Reads repeat every 15 seconds** while a view shows them, and stop when none does.
  What waits on the person comes from the controller's own list, which carries its
  workers' items; a worker's decision in the side panel reads its options and why through
  `/read/decisions` while the panel is open (`web/src/workers/waiting.ts`, the one place
  that does).

## Tenants

Each worker's credential belongs to a tenant, and the controller's hello names it. Until
the store records a worker's tenant, every worker is reported in the default tenant. The
worker records the first tenant it is linked in, in `cluster-link.json`, and shows it in its
link. The controller lists a worker only once it has accepted the hello, at its first frame
after it. If a later hello names another tenant, the worker refuses the link (state `refused`,
with both tenants in the reason) and retries slowly: a credential does not move between
tenants. Enrol it again (`shepherd worker add` on the controller, `shepherd cluster join`
on the worker) to link it in the new one. A controller that names no tenant is not a
change.

## Commands

| Command | Where | Does |
|---|---|---|
| `shepherd worker add <name> [--owner USER]` | controller | Names a worker and shows its enrolment code once; its owner is you, or the user named |
| `shepherd worker list [--json]` | controller | Lists workers, as `cluster status` does |
| `shepherd worker revoke <name>` | controller | Deletes its credential and closes its link; `worker add` enrols it again |
| `shepherd worker remove <name>` | controller | Revoke, and forget the name |
| `shepherd worker confirm <name>` | controller | Accepts a changed daemon id (below) |
| `shepherd cluster join <url> <code>` | worker | Enrols this daemon and starts linking |
| `shepherd cluster status [--json]` | either | Workers, or this worker's link |

Adding, revoking, removing and confirming are the person's: the operator token, or a browser
session signed in with `--allow-settings`. The front desk can read the cluster and nothing
more. Over HTTP they are `POST /v1/cluster/workers` with `{"name": "...", "owner": "..."}`, and
`POST /v1/cluster/workers/{name}/revoke`, `/remove` and `/confirm`.

## Old names

This feature first shipped calling the controller a hub and the workers members. The old
names still work for one release, and each says what replaces it:

| Old | New | What happens |
|---|---|---|
| `cluster.role: hub` | `cluster.role: controller` | Read as `controller`, with a config warning |
| `cluster.hub: <url>` | `cluster.controller: <url>` | Read as `cluster.controller`, with a config warning. Both set to different addresses is an error |
| `shepherd member ...` | `shepherd worker ...` | Runs the same thing, after a note on stderr |
| `/v1/cluster/members...` | `/v1/cluster/workers...` | Both prefixes are served |

Config warnings are logged when the daemon starts and printed by `shepherd daemon reload`,
`daemon restart` and `daemon check` (see [config.md](config.md)). The link itself is
unchanged, so a controller and a worker on either side of the rename keep linking: the
enrolment answer carries the controller's id under both `controller_daemon_id` and the old
`hub_daemon_id`, and a worker reads either.

## How the link works

- A worker opens `GET /v1/cluster/link` with its credential and the header
  `X-Shepherd-Daemon-Id`, and upgrades it to a WebSocket (`github.com/coder/websocket`).
- Each side sends a hello (daemon id, version, `api_level`, capabilities). The controller's
  names the worker's `tenant`; the worker's names the capability `repos`. Once the worker
  accepts the controller's hello it sends a `repos` frame (its whole report, replacing the
  last) and a status (runs going, items waiting), then a status at every ping and a `repos`
  frame when its repos or agents change. The controller lists the worker from its first
  frame after the hellos. The controller records what the worker reports. No frame names a
  role.
- Each side ignores a frame type or field it does not know, so the report, the tenant and
  calls were added without moving `api_level`: an older controller drops them, and an older
  worker sends neither.
- A worker that serves reads names the capability `read` in its hello, and one that takes
  actions names `act`. The controller then sends `call` frames: an id, a deadline in
  milliseconds (a duration, so the two clocks need not agree), an idempotency key, a method
  and a path with its query; an action adds its body and `user`, `role` and `actor` (who
  asked). The worker
  answers each with a `reply` frame carrying the id, the status and the JSON body. Many
  calls share the link at once, matched by id; the worker serves eight at a time and
  queues the rest until their deadline. Past the deadline the controller stops waiting and
  the worker cancels the read and sends nothing; a late reply is dropped. A worker without
  the capability is never sent a call for it.
- A worker that names `events`, linked to a controller that does, sends `events` frames
  (new feed items, with its `feed_epoch`) and `waiting` frames (its open decision and
  request items and its open lanes, the whole of each), checked every 250 ms. The worker's
  hello carries its `feed_epoch`, and the controller's hello carries `feed_after`: -1 when
  it has filed nothing from the worker, otherwise how far it has filed from that epoch.
- A reply carries at most 1 MiB of answer, and the controller reads a worker's frames up
  to that much more than the 64 KiB limit; a bigger answer is refused by the worker with
  502, "read less at once".
- Each side pings every 20 seconds; two pings in a row with no pong close the link.
- A dropped link is redialled after a random wait between zero and a step that doubles from
  one second to a cap of 60. A `Retry-After` from the controller is a floor. A link that
  reached the controller's hello starts the step again.
- A worker has one link. A second from the same worker replaces the first.

## Trust

- A link credential has the `link` role. It opens the link and nothing else: every other
  route answers it 403, the acting routes included. Its prefix (`shl_`) means a device token
  is never taken for one and a link credential is never taken for a device token.
- The controller keeps credentials as hashes. A revoked credential drops the live link and
  is refused at the next dial.
- Each daemon has an id (a random UUID in `daemon.id` in its Shepherd home, shown in
  `GET /v1/status`). The controller records the id a worker enrolled with. A link from the
  same credential with a different id (a reinstall, or another machine) is refused with 403
  and shown as `refused` with the new id, until `shepherd worker confirm <name>`.
- Enrolment is the one call with no token: the code is the proof. It works only on a
  controller.

## Choices this version made

| Choice | Why |
|---|---|
| The names are controller and worker; hub and member are read for one release | The project's vocabulary; a daemon already upgraded must still understand one that is not |
| A frame is one WebSocket text message holding one JSON object | The WebSocket already frames messages, so a length prefix adds nothing |
| The wordlist is the EFF short list without `yo-yo`: 1295 words | A word with a `-` would not split back out of a code |
| Enrolment codes and credentials are in the store; the daemon id and the worker's credential are files in the Shepherd home | A restarted controller keeps its workers; a worker keeps its credential out of the config |
| `cluster.controller` is optional once a credential exists | The credential file already names the controller it is for |
| A worker whose id changed gets `Retry-After: 60` | It is waiting on a person, so it need not retry fast |
| Status goes up at each ping rather than on change | Simplest; the controller's view is at most 20 seconds old |
| Repos and agents are checked at each status and sent on change | A change shows within one interval, and an unchanged report costs nothing on the wire |
| A worker's report is kept in memory with its link, not in the store | It describes the machine now; an offline worker's old report would mislead |
| A worker refuses a changed tenant rather than following it | Which tenant a machine works for is the person's choice, made by enrolling it |
| One read route, `/v1/cluster/workers/{name}/read/{path}`, mapped to the worker's own path | The worker's list decides what may be read, so a newer worker's list works through an older controller, and clients read the worker's own answer shapes |
| The worker keeps the allow list, by capability, and the controller sends whatever it is asked | The worker is the lane's home and the one that must say no; a compromised controller cannot widen it |
| Reads are answered by the worker's own API, as a viewer | The same handlers, tenant views and role rules as every other caller, with writes refused twice over |
| The last answers are kept in memory, not stored | They show an offline worker's state as it was, marked stale; a copy of a worker's state is the journal's job |
| `api_level` stays 1 | An older controller never sends a call, and an older worker never names `read` or `act`, so neither meets a frame it misreads |
| One act route, the POST twin of the read route | One rule (member) and one list, the worker's, as for reads |
| An action takes the person's role capped at member, and acts for no user of the worker's | The controller can ask for an agent's work and nothing an admin decides; a name that matches a local user borrows nothing of theirs |
| Idempotency keys are kept in the worker's memory for 10 minutes, not stored | A retry comes within seconds; a restart ends the runs an action would touch, so a key outliving one would guard nothing |
| An action on an offline worker is refused, not queued | A queued action would run later than the person meant, and the journal that would carry it is a later step |
| A worker's owner is a user id on the worker's row, set when it is added | The simplest tie to a person that a hosted controller, where only an owner adds workers, can still set for someone else |
| A `--worker` command line's actions are keyed `K.1`, `K.2`, ... from one key per command line | Running the same command again with `--idempotency-key K` sends the same keys in the same order, so a retry after a timeout does nothing twice |
| `--worker` on the CLI rather than routing by repo | A command says which machine it acts on, and nothing moves from one to another without the person saying so |
| A worker's feed items are filed in the tenant's own feed, with no ref | The feed, its stream and the desk already scope by tenant, and a worker's id never points at a controller row |
| Filed once by worker, daemon id, feed epoch and the item's own id | A reconnect, a resent frame, a reinstall or a replaced store can neither file twice nor silence new items |
| Waiting items kept with the link, lanes in the store | Waiting on you shows what the worker can answer now; which worker a lane is on must outlive the link, for routing and the guard |
| Every events and waiting frame bounded by its size as JSON | A frame over either side's read limit would close the link at every reconnect |

## Not here yet

Buffering a worker's events while offline and replaying them as one block, a worker's
decisions in the controller desk's waiting line, the desk's context for a worker's items
in the web UI, a read or action that picks its worker by itself, a read with no worker
named that covers every worker, scope leases for a repo shared by several workers, and
spend across machines are later steps. A worker's own desk and repos are
untouched and keep working while it is unlinked.
