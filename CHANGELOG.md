# Changelog

All notable changes to uBixShepherd are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project follows
[Semantic Versioning](https://semver.org/) as described in
[docs/VERSIONING.md](docs/VERSIONING.md). While Shepherd is in beta, a change to a public
interface (the CLI, the config file schema, the HTTP API, the MCP tools or the hook
protocol) is listed under **Interface changes** in the release that makes it.

## [Unreleased]

## [0.7.0-beta.1] - 2026-12-30

Shepherd can now run hosted and across machines. A daemon can take a login over HTTPS
(hosted mode), hold users, tenants and roles, and be installed on Kubernetes from a Helm
chart. It can act as a controller that laptops and worker pods link to: the controller
reads and drives each worker's lanes, runs, decisions and requests, and its web UI shows
them in one place. A daemon on its own is still a complete tool, and clustering is opt-in.
The web UI gains Files pages laid out like a forge, Settings sub-pages, a Workers view, a
sidebar in Work, Watch and Settings sections, and desk questions that answer like
decisions. Projects are renamed groups, and the hub and members are now the controller
and workers: the old names are still read for one release, with a warning. The store's
migrations move every row into one tenant, `default`, and an older binary refuses the
store afterwards, so back up `shepherd.db` before upgrading. The longer form is in
[docs/releases/0.7.0-beta.1.md](docs/releases/0.7.0-beta.1.md).

### Added

- **Hosted mode.** A daemon with `daemon.public` opens a second listener beyond loopback,
  served over its own TLS or behind a trusted proxy, with an owner login: a password, a
  TOTP second factor, recovery codes, browser sessions and device tokens, rate limited.
  `shepherd account` sets the login, `shepherd login --host https://...` signs a CLI in,
  and the web UI has a sign-in page and a device list in Settings. The public listener opens
  only once an account exists. See [docs/hosted.md](docs/hosted.md).
- **Clustering: workers linked to a controller.** A hosted daemon with
  `cluster.role: controller` names a worker and gives it a one-time code of eight words,
  good for five minutes; `shepherd cluster join <url> <code>` on the worker trades it for a
  link credential, and the worker then dials out and holds one WebSocket open, so a laptop
  behind NAT or a VPN works. `shepherd cluster status` shows the link from either side.
  See [docs/cluster.md](docs/cluster.md).
- **Desk replies say what they are about.** Each front desk turn is labelled with the
  groups, repos, lanes and workers it touched, derived by Shepherd from the tools the desk
  called (never asked of the model) and stored on the turn's `turn_end` event. The web
  thread shows them as chips linking to the group, repo files, lane and worker pages, and
  `shepherd chat` prints the same labels under its desk's replies. See
  [docs/desk.md](docs/desk.md#what-a-reply-is-about).
- **Desk questions in the `shepherd chat` dock.** Open desk questions wait in the dock
  beside decisions with their numbered options and recommendation. A number picks, and
  `/reply <question> <words>` answers in your own words. See
  [docs/chat.md](docs/chat.md#questions-from-the-front-desk).
- **A desk question is never lost, and has a decision's shape.** When a front desk reply
  asks the person something under "Needs you:" and the turn recorded no question, Shepherd
  records one from that section itself, so it waits in Waiting on you with a `Q` id even
  when the desk forgot `question_open`. Items that name something already waiting (`D410`,
  `!287`) are left out. `question_open` takes options and a recommendation as `ask_human`
  does, and the desk's brief asks for them whenever there is a real choice. Each question
  asked, answered (with the person's words) or skipped is a line in the feed, so History's
  Answers lists desk questions beside decisions. See
  [docs/desk-questions.md](docs/desk-questions.md#never-lost-shepherd-records-what-the-desk-forgot).
- **Desk questions answer like decisions in the web UI.** A question opened from the Inbox
  or the counter shows as a decision does: its id, the numbered options with the desk's
  recommendation marked, and a box for your own words; `1` to `9` pick, Cmd+Enter sends and
  the next waiting item opens. Under the desk's message, a question with options shows them
  as chips with a send button. History's Answers lists desk questions asked and answered,
  by their `Q` ids. See [docs/desk-questions.md](docs/desk-questions.md#web).
- **The Files pages, laid out as a forge shows a repo.** Files is a table of every repo to
  read, with its group, where it is read from (this daemon, or each worker online or not),
  the last commit on its default branch and its open lanes, and a filter. A repo's page has a
  header with where and at what it is read, a ref picker (default branch, open lanes,
  branches, tags, or a typed ref, found by typing), and Files, History and Search views. A
  directory lists its entries in a table with each one's last commit and age and a file's
  size, under the commit that last changed the path; a file has a bar with its line count,
  size and language, Rendered and Source for markdown, Wrap, Raw, Copy path and Copy
  permalink (pinned to the commit), line numbers that link (`?L=12`, shift-click for
  `?L=12-20`), and an outline beside a long document. History lists the commits that changed
  a path by day; Search shows the repo search's hits by file with the match marked. A worker
  of an older version reads as before, the page saying what its version does not report. See
  [docs/repo-files.md](docs/repo-files.md#web-ui).
- **A repo's history and refs for its file reads.** Three new read-only routes, served
  through a worker's link like the other file reads: `GET /v1/repos/{id}/commits` (the
  commits that touched a path), `GET /v1/repos/{id}/last-commits` (the last commit of each
  entry of a directory, in one bounded walk of the history, cached by commit) and
  `GET /v1/repos/{id}/refs` (branches on origin, local branches and tags). A worker of an
  older version answers them 403. See [docs/repo-files.md](docs/repo-files.md#api).
- **Settings as sub-pages.** The web UI's Settings is split into General, Tenant, Agents,
  Workers, Users, the Policy pages, Repos and Group config, each at its own address
  (`#/settings/<page>`), listed under Settings in the sidebar while one is open. Every page
  keeps the staged edit, diff and confirm, and they share one draft, so changes made on
  several pages save as one. Repos shows how many keys each repo sets over the defaults;
  Tenant lists the keys the tenant's settings set; Users says that people and roles are
  managed with `shepherd user`. The old `#/settings` and `#/settings?scope=` addresses open
  the matching page. See [docs/web-settings.md](docs/web-settings.md#the-pages).
- **Read a repo's files in the web UI, with markdown rendered.** A repo's files have their
  own page, `#/repos/<repo>/files/<path>` (and `#/workers/<name>/repos/...` for a worker's
  repo), at the base branch, a ref or an open lane's HEAD. A directory lists its entries with
  its readme rendered under them; a markdown file is rendered (tables, task lists,
  highlighted code, links between files that stay in the viewer) with **View source**; other
  text files are numbered and lightly highlighted; a binary or too large file says so with
  its size. Everything from a repo passes DOMPurify, external links open with
  `rel="noopener noreferrer"`, and remote images are never fetched. Reached from repo names
  on Groups and a group's page, a lane's Files tab, a worker's lane and repo, and Files. The
  new libraries (markdown-it, DOMPurify, highlight.js) load only with these pages. See
  [docs/repo-files.md](docs/repo-files.md#web-ui).
- **Read a repo's files from the right worker.** On a controller, a repo only workers hold
  is read on the worker the cluster's route chooses (a lane's own worker, else the primary
  worker, else the freshest copy). The page says where the content came from and when it
  was fetched, and offers the other workers that hold it; Files and each worker's page link
  to the files, and Settings, Workers sets `cluster.primary_worker`. Interface change:
  `GET /v1/cluster/route?for=read` also answers `fetched` and `candidates`. See
  [docs/repo-files.md](docs/repo-files.md#which-worker).
- **Workers in the web UI.** A controller's sidebar has **Workers**: a row per worker
  with whether it is linked (or when it was last seen), its version, open lanes, runs
  going, items waiting on you and what it spent today, opening in the side panel. Each
  worker has a page (`#/workers/<name>`) with its link and recent links and drops, an
  "update available" note when it is older than the controller, its running and recent
  runs with cost and log, its open lanes by group, its waiting items answered in place, its
  repos and their groups, its agent CLIs and whether each is signed in, and Revoke and
  Remove behind a confirm. Settings, Workers keeps enrolment and links to each page.
  Interface changes: `GET /v1/cluster` gives each worker its `history` of links and drops
  (kept in the controller's memory, the newest 20), and a worker serves
  `GET /v1/agents/signin` over its link. See [docs/cluster.md](docs/cluster.md#in-the-web-ui).
- **Read a repo's files.** `shepherd repo files <repo> [path]` lists a directory and
  `shepherd repo cat <repo> <path>` prints a file, read-only, from git at one commit: the
  repo's base branch as of its last fetch by default, `--ref` for a branch, tag or commit,
  or `--lane` for an open lane's HEAD. Text is shown up to 160 KiB; a binary or larger file
  is named with its size. Paths are repo-relative with no `..`, refs are plain names,
  and a symlink is listed but never followed. Both work with `--worker`: a controller reads
  a worker's repos through its link, only in the caller's tenant. Interface changes:
  `GET /v1/repos/{id}/files` and `GET /v1/repos/{id}/file`, both served over a worker's
  link, and the MCP tools `repo_files` and `repo_cat`. See
  [docs/repo-files.md](docs/repo-files.md).
- **Edit a tenant's settings in the web UI.** Settings has **Editing: Config file | This
  tenant**. This tenant edits the tenant's settings in the store with the same form, diff
  and confirm for risky lines, shows where an unset value comes from (`from the file`,
  `inherited` or `default`), and leaves out the machine's rows. Switching is refused while
  changes are staged. On Config file, a key the tenant's settings override is marked
  **Tenant overrides** with the value in force. See
  [docs/web-settings.md](docs/web-settings.md#this-tenant).
- **A tenant's repo profile goes with each action to a worker, capped there.** When the
  tenant keeps settings in the controller's store, every action through a worker's link
  carries the tenant's repo profiles for the worker's repos, matched by normalised origin
  as project members are, else by name. The worker runs on them
  capped by its own config: autonomy and `agent.permission_mode` take the lower of the
  two, `plan_first` is on when either has it, `forbid` and merge bots are both lists,
  allowed agents are those both allow, and the gate, setup and other commands stay the
  worker's. The worker keeps them by tenant across a restart, and drops a tenant's when it
  keeps no settings, never another's. Settings that do not load refuse the action with 409,
  and a failure of the controller's own is a 500. Interface changes:
  `profiles` on the link's call frame. See
  [docs/tenant-settings.md](docs/tenant-settings.md#runs-on-a-worker).
- **Tenant settings in the store.** Repo profiles, projects, the model policy, keep-going,
  the desk and the daily budget can now be kept in the store per tenant, over
  `config.yaml` key by key: a value set in the store wins, a mapping merges key by key, and
  anything the store leaves out keeps the file's value. Only the default tenant has the
  file under it, and its settings are what the daemon runs on, put in force at once on a
  save. With nothing in the store nothing changes. `shepherd settings show` lists each
  value with where it came from, and `shepherd settings import <config.yaml> [--dry-run]`
  imports a file once, showing the entries, the diff and any risky lines first; risky
  lines need `--confirm`, and a second import writes nothing. Interface changes:
  `GET` and `PUT /v1/tenant-settings`, `POST /v1/tenant-settings/preview` and
  `POST /v1/tenant-settings/import`, readable by a viewer and changed by an admin of the
  tenant, never by the desk or an agent; the `shepherd settings` command; a store
  migration adding `tenant_settings`. See [docs/tenant-settings.md](docs/tenant-settings.md).
- **Sign an agent CLI in from Shepherd.** A front desk turn or run that fails because
  Claude Code is not signed in on the daemon's machine now says "Claude isn't signed in on
  <machine>": the desk records one `signin` event instead of the CLI's made-up reply and a
  generic error, and the run gets the diagnosis `not_signed_in` with the fix `sign_in`. A
  person then pastes an Anthropic API key or a token from `claude setup-token`, with
  `shepherd agents login claude` (read from standard input, never the command line), and
  no access to the daemon's container. The daemon keeps it in its home, mode 0600, never
  in the store or a log, masks the value in everything it redacts, and gives it only to
  Claude Code's processes, as `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN`, for work of
  its tenant: the person's own sign-in for their turns and runs, else the tenant's, which
  an admin sets. Shepherd never gives it to another tenant's work or shows it to another
  tenant (agents still run as the daemon's OS user; the page says what that means).
  `shepherd agents` shows the kind and when it was set, never the value, and
  `shepherd agents logout claude` forgets it.
  Interface changes: `GET /v1/agents/signin`, `POST /v1/agents/{agent}/signin` and
  `POST /v1/agents/{agent}/signout`; the desk event kind `signin`; the diagnosis kind
  `not_signed_in` and fix op `sign_in`; `shepherd agents` with no subcommand lists the
  sign-ins; the `agent_signins` MCP tool. See [docs/agent-signin.md](docs/agent-signin.md).
- **The Sign in panel in the web UI.** The desk's "Claude isn't signed in" event has a
  **Sign in** button, a run that failed for it has **Sign Claude in**, and Settings lists
  each agent's sign-in under Agents. Each opens a side panel that shows what is kept for
  you and for the tenant (kind and when, never the value), takes a pasted API key or
  setup-token token in a password field with its kind told from the prefix, lets an admin
  keep it for everyone in the tenant, and confirms before it signs in or out. See
  [docs/agent-signin.md](docs/agent-signin.md#the-sign-in-panel).
- **`shepherd feed`** prints the daemon's feed through the HTTP API: the newest items
  (`--limit`, default 20), one line each with its time and event, then with `--follow` each
  new one as it happens; `--json` prints one object per line. It works with `--host`. The
  newest items are also the `feed_recent` MCP tool. See [docs/cli.md](docs/cli.md).
- [docs/kubernetes.md](docs/kubernetes.md) says how to manage users in a hosted pod with
  `kubectl exec ... -c shepherd -- shepherd ...`: set or reset the owner's password, add
  users, set roles, reset a password, sign out and remove; the README's Read next table
  links it.
- **Close and ship a worker's lane from the controller.** A worker now takes
  `POST /v1/lanes/{id}/close` and `POST /v1/lanes/{id}/ship` through the link, as the person
  who asked and once per idempotency key, like its other actions. `shepherd --worker NAME
  lane close` and `lane ship` work, and the web UI's page for a worker's lane has Ship lane
  and Close lane, the close after a confirm that can force it. A ship runs the repo's gate
  on the worker for up to 25 minutes rather than the one minute other actions have; the
  controller still answers after 10 seconds, and a retry with the same key gets the ship's
  answer without shipping twice. A key is now kept while its action runs, and for 10
  minutes after it ends. See [docs/cluster.md](docs/cluster.md#acting-on-a-worker).
- **Projects on a controller include the repos its workers hold.** A controller holds no
  checkouts, so its projects looked empty. A project member now matches a worker's repo by
  normalised origin (the SSH and HTTPS forms, with or without `.git`, in any case of host,
  are one repo): through the remote of a controller repo by that name, a member written as
  a remote (`gitlab.example.com/group/app`), or the name the worker gives the repo. The
  Projects list and a project's page show those repos and the workers' open lanes with
  each one's worker, and the Board shows a worker's lanes under their project, keeping
  only the rest under **On workers, in no project**. Only the caller's tenant's workers
  count. Interface changes: `worker_repos` and `worker_lanes` on `GET /v1/projects`,
  `GET /v1/projects/{name}` and `GET /v1/unassigned`, and Unassigned is listed when only a
  worker's repo or lane is in no project.
- **A worker's events reach the controller.** While linked, a worker sends its run
  outcomes, decisions and their answers, requests, gate results and lane changes up the link.
  The controller files each once in the worker's tenant's feed ("on work: ..."), by the
  worker's daemon id, feed epoch and own id. A reconnect files nothing twice and files what
  was made while the link was down. A worker whose store was restored or replaced starts a
  new epoch, so its new events are filed. The worker's open decisions and requests show in
  the controller's Waiting on you, with `worker` set and ids like `work:D12`, and are
  answered through `/act/`. The controller stores which lanes live on which worker:
  `GET /v1/cluster/route?lane=` answers a lane's worker, `GET /v1/cluster` lists each
  worker's `lanes`, and the controller runs no agent of its own in a repo a stored lane
  names, even while its worker is offline. Every events and waiting frame is kept under
  48 KiB, and what a waiting frame leaves out is counted. Another tenant sees none of it.
  Interface changes: link capability `events`; frame types `events` (`feed`, `feed_epoch`)
  and `waiting` (`waiting_items`, `lanes`, `waiting_truncated`, `lanes_truncated`);
  `feed_epoch` on the worker's hello and `feed_after` on the controller's; HTTP `worker` on
  Waiting on you items and worker-prefixed stable ids, `lane` on `GET /v1/cluster/route`,
  and `lanes`, `waiting_truncated` and `lanes_truncated` on each worker in
  `GET /v1/cluster`; tables `worker_feed` and `worker_lanes`; `api_level` stays 1. See
  "A worker's events at the controller" in [docs/cluster.md](docs/cluster.md).
- **The web UI works through workers.** On a controller, the Board, Projects and Runs show
  each online or recently seen worker's lanes, repos and runs, read through the link, and
  the Inbox lists a worker's decisions and requests as the controller's list carries them,
  each with a chip naming its worker and, for an offline worker's last answer, when it was
  last seen. A worker's items keep its own ids (`open=lane:4@work`,
  `#/workers/work/lanes/4`), so they never mix with the controller's. From the page a person opens a lane (routed by the repo's origin to their
  own worker first), starts, continues and stops a run, answers a decision and closes a
  request, each with an idempotency key that a **Try again** after a timeout reuses; an
  offline, older or refusing worker's answer is shown in words. Settings shows each
  worker's owner and open lanes and how many a cut list left out, takes an owner when
  adding one, and shows the new code with the whole join command to copy.
- **The controller acts on a worker through the link.** `POST
  /v1/cluster/workers/{name}/act/{path}` is the worker's own `POST /v1/{path}`, taken on the
  worker: open a lane, start, continue or stop a run, answer a decision or a desk question,
  close a request. Nothing else is taken, whatever the controller asks. The run happens on
  the worker and reads back through `/read/`, which now also serves `resolve` and a run's
  log. The call carries the person who asked, by name, with their role there capped at
  member on the worker (a viewer stays a viewer), and whether a person or the desk asked;
  Crook on the worker records the person as `controller_user`. An `Idempotency-Key` names
  an action: the worker keeps each completed answer for 10 minutes and does a repeat once;
  a link failure before the action ran is not kept, and an action that ran out of time
  partway is kept as of unknown outcome and never run again. An
  action on an offline worker is refused at once, never queued, and an older worker is
  reported as not taking actions. `GET /v1/cluster/route` says which worker serves a repo by
  its origin: a lane's own worker, then the caller's own (a worker's owner is the user who
  added it, or `shepherd worker add --owner USER`), then any online worker in the tenant with
  the repo and the agent. The controller no longer starts a run of its own in a repo an
  online worker in the caller's tenant reports. On the command line, `--worker NAME` sends a
  command's requests through that worker, with its actions keyed from one key per command
  line (`--idempotency-key K` or `$SHEPHERD_IDEMPOTENCY_KEY` to reuse one); a timed-out
  action prints the key and the command that retries it at most once. Interface changes: link capability `act`, call
  frame fields `user`, `role` and `actor` (and `body` on a call); HTTP `POST
  /v1/cluster/workers/{name}/act/{path...}` (member), `GET /v1/cluster/route` (viewer), the
  `Idempotency-Key` header, `owner` on `POST /v1/cluster/workers` and on each worker in `GET
  /v1/cluster`, and `GET /v1/resolve` and `GET /v1/runs/{id}/log` on the read list; CLI
  globals `--worker` and `--idempotency-key`, `$SHEPHERD_IDEMPOTENCY_KEY`, and `shepherd
  worker add --owner`; a schema migration adds
  `cluster_members.owner`; `api_level` stays 1. See "Acting on a worker" in
  [docs/cluster.md](docs/cluster.md).
- **The controller reads a worker's lanes, runs, decisions and requests through the link.**
  `GET /v1/cluster/workers/{name}/read/{path}` is the worker's own `GET /v1/{path}` with
  the query as it is, answered by the worker's API and returned with whether it is live: a
  worker that is online answers within 10 seconds or the read is given up at both ends; one
  that is offline gives the last answer to the same read, marked stale with its age and
  since when it is offline, or 503 "offline since" at once when there is none. A worker
  serves only reads of its workspaces, repos, lanes, runs, one run, decisions and requests,
  as a viewer in its default tenant, and refuses anything else with 403, whatever the
  controller asks. Many reads share the link at once. A caller reads only the workers of
  its own tenant, and an older worker is reported as not supporting reads, not as an
  error. Interface changes: link frame types `call` and `reply` (fields `call_id`,
  `deadline_ms`, `idempotency_key`, `method`, `path`, `status`, `body`), capability
  `read`, and HTTP `GET /v1/cluster/workers/{name}/read/{path...}`; `api_level` stays 1,
  since an older controller never sends a call and an older worker never names `read`.
  See "Reading a worker" in [docs/cluster.md](docs/cluster.md).
- **Workers report their repos and agents, in their tenant.** Once linked, a worker sends a
  `repos` frame with its managed repos by origin (normalised, so the SSH and HTTPS forms of
  one remote are one repo) with its local name for each, and the agent CLIs it can start;
  it sends another when either changes, checked at each status, so a change shows at the
  controller within one status interval. A report is capped at 500 repos and 48 KiB, with a
  count of any left out, and a failed read of the worker's repos keeps the last report. The
  controller keeps the report with the live link, never in the store, and lists a worker
  only once it has accepted the controller's hello. The controller's hello names the tenant
  of the worker's credential, which is the default tenant for every worker until the store
  records a worker's tenant; the worker records it and refuses a link whose tenant changed
  until it is enrolled again.
  `shepherd cluster status`, the `cluster_status` MCP tool and Settings, Workers list each
  worker's tenant, agents and repos. An older worker still links and shows as not
  reporting; an older controller ignores the new frame and fields, so `api_level` stays 1.
  Interface changes: link frame type `repos`, capability `repos`, frame fields `tenant`,
  `repos`, `agents` and `repos_truncated`; HTTP `GET /v1/cluster` worker fields `tenant`,
  `repos`, `agents` and `repos_truncated`, and link field `tenant`. See "What a worker reports" in [docs/cluster.md](docs/cluster.md).
- **Users on a hosted daemon.** `shepherd user add|list|role|set-password|signout|remove` (on
  the daemon's machine) gives more people their own login: password, second factor, recovery
  codes, device tokens and sessions. `shepherd login --user` and the login routes' `user` field
  name who signs in; with none it is the owner, as before. Each user sees and signs out only
  their own devices and sessions, lockouts count per user, and an unknown user gets the
  wrong-password answer. Users have a role per tenant (owner, admin, member, viewer). See
  "Users" in [docs/hosted.md](docs/hosted.md).
- **Tenants and roles are enforced.** Every request acts in one tenant with the caller's role
  there: a user in one tenant gets it, a user in several names one with the
  `X-Shepherd-Tenant` header or `shepherd --tenant SLUG`, and the operator token acts in
  `default` or the tenant it names. Viewers read; members open lanes, start runs and answer
  decisions; admins change the tenant's settings, repos, workspaces and briefs; changing the
  deployment itself (its config file, upgrade, shutdown, cluster workers, sign-in, users and
  tenants) needs an owner of `default`, and only such an owner's hosted login may save
  settings. Another
  tenant's rows answer 404, and the daemon's own routes (config, upgrade, cluster, users, the
  front desk) are the `default` tenant's for now. Interface changes: HTTP requests take an
  optional `X-Shepherd-Tenant` header; a role too low, or a tenant other than `default` on a
  deployment route, gets 403, a tenant the caller is not a member of gets 403, and one the
  operator names that does not exist 404; CLI global option `--tenant SLUG`. See "Tenants
  and roles" in [docs/hosted.md](docs/hosted.md).
- **Tenants can be added.** `shepherd tenant add <slug> [--name N] [--owner USER]`, `list`,
  `rename` and `remove` manage the deployment's tenants. An owner of `default`, or the
  operator token, makes, renames and removes them; each user lists the tenants they are a
  member of, without naming one. Removal refuses `default` and any tenant that holds work;
  `--force` takes only its memberships with it. Interface changes: new CLI command
  `shepherd tenant`, and HTTP routes `GET /v1/tenants`, `POST /v1/tenants`,
  `POST /v1/tenants/{slug}/rename` and `POST /v1/tenants/{slug}/remove`. See "Tenants and
  roles" in [docs/hosted.md](docs/hosted.md).
- **Run and desk tokens act in their own tenant, for a user.** An agent's token acts in the
  tenant of its run's lane, as the user who started the run, and a desk turn's token in the
  tenant of the desk's workspace, as the user who sent the turn; each is refused another
  tenant, and holds the role that user has there now (a run or turn Shepherd started is a
  member; a turn the operator sent is the operator's). What a run does through the API
  lands in its tenant, with its feed items, and spend is recorded in the tenant of the run
  it names or of the request. Crook's verdicts record the user. Another tenant's id now
  answers exactly as an id no row has, wherever a request names it. The front desk reads
  and writes only the default tenant's rows, and another tenant's workspace has no desk.
  Interface changes: run field `started_by` and Crook verdict field `user` in HTTP answers;
  a store migration adds `runs.started_by` and `crook_verdicts.user_id`.
- **Background work writes in the tenant of the row it is about.** A run's start and end,
  routing, held and queued starts, the forge watcher, keep-going and the Fold's artifact notes
  put their feed items, spend, usage and held starts in the tenant of the lane, run, request
  or item they concern, and muster runs once in each tenant. Budgets count each tenant's
  spend on its own, and usage and spend reports join only the tenant's own runs. So the feed
  of one tenant no longer shows another's background work.
- A Helm chart for Kubernetes in `deploy/charts/shepherd/`: the StatefulSet, Service,
  Ingress, NetworkPolicy and backup CronJob, with the host name, issuer, storage class,
  pull secret and private egress as values, an optional ExternalSecret for the credentials,
  and an optional VolumeSnapshot after the store backup. See
  [docs/kubernetes.md](docs/kubernetes.md).
- The container image carries the Claude Code and OpenCode CLIs, pinned and checksum-verified
  for amd64 and arm64, so a worker pod can run agents. `check-image.sh` checks both. The
  `shepherd-credentials` Secret keys, including the ssh key and known hosts, are documented
  in [docs/kubernetes.md](docs/kubernetes.md).
- OpenCode runs in a repo with `autonomy.push: agent` may run `glab mr create`, so the
  agent can open its lane's merge request; approve, note and merge stay denied. A new
  per-repo `agent.opencode.allow` list adds bash command patterns to an OpenCode run's
  allow rules, checked when the config loads: a pattern may not allow `git push` or a
  `glab mr` approve, merge, note or resolve, and the built-in denies still win. Interface
  changes: config `agent.opencode.allow`. See [docs/opencode.md](docs/opencode.md) and
  [docs/config.md](docs/config.md).
- A Review bots page in the web UI: per repo, what a review bot did (jobs, proposals,
  dismissals, what needs you, fixes pushed, spend), read from the forge's labels, threads and
  notes with nothing stored. Bots are named under the new `review_bots:` config section.
  Interface changes: config `review_bots`, HTTP `GET /v1/review-bots`. See
  [docs/review-bots.md](docs/review-bots.md).
- Crook posts a `crook` line to the feed when it allows a consequential action: an
  agent's push or a tag push, once per action, lane and run in ten minutes. It names the action, the lane,
  the rule and the reason, and has its own glyph in the web timeline and the chat thread.
  Other proceeds stay in the log only. The README now links
  [docs/crook-why.md](docs/crook-why.md). The feed gains the event `crook`.
- Projects: `brief_source` reads the approved brief from a file in a workspace repo
  (default `projects/{name}/brief.md`, at the default branch tip). The project's brief
  view shows it, falling back to the store's brief when the file is missing; agents are
  still given the stored brief until a follow-up. See [docs/groups.md](docs/groups.md)
  (projects are now groups).
- OpenCode runs can read pipelines and jobs with `glab ci list`, `view`, `status` and
  `trace`, and with `glab api` GET calls on a project's pipelines and jobs. Retry, cancel,
  run, delete and any `glab api` call with another method, fields or a body stay refused.

- Every item in Waiting on you carries a short stable id, shown the same way in the web
  Inbox, the chat strip and the desk's `[Waiting on you (N)]` line, so a reply such as
  "D410 yes" or "Q271 a" names one item. It is derived from the item's kind and record id
  (`D` decision, `Q` question, `R` request, `N` next-up item, `W` approved scope widening,
  `B` blocked run, `S` lane to ship, `F` merged lane's files, `<repo>!<number>` merge
  request), so it never changes between reads. The API item gains `id` and, for a blocked
  lane, `run_id`. See [docs/waiting-on-you.md](docs/waiting-on-you.md).
- Approving a scope decision widens the lane in the same answer, with no separate
  `lane_widen` step. The paths the question names are added when the person approves; if
  another open lane holds an overlapping glob the answer stands, the lane stays narrow and
  the feed says why. CI configuration, git internals and hooks, and secrets-like paths are
  never added this way. See [docs/desk.md](docs/desk.md).
- A repo can set `agents: [claude]` to limit which agent CLIs may start runs in it. The
  daemon refuses any other agent, including on a continued run, with an error naming the
  repo and its allowed agents. Unset allows all; unknown names are rejected at load.
- `shepherd login` and `shepherd logout` are registered commands, shown in
  `shepherd help` and dispatched to the hosted login and logout.
- **Sign out in the web UI.** On a hosted daemon the sidebar's footer says who this browser
  signed in as and offers Sign out, which ends this browser's session only: the user's other
  sessions and device tokens keep working, so it needs no confirm. The sign-in page then
  shows, and signing in from it, as the same user or another, starts the app afresh.
  "Sign out everywhere" stays in Settings. See "Managing sign-ins" in
  [docs/hosted.md](docs/hosted.md).

### Changed

- **The web sidebar is in sections: Work, Watch and Settings.** Inbox and Conversation stay
  at the top; **Work** holds Board, Next up, Groups, Files, Runs and Artifacts; **Watch**
  holds Workers, Timeline, History and Usage; Settings and Status follow. Rules, Classifiers,
  Guardrails and Review bots are no longer views of their own: they are Settings sub-pages
  under a **Policy** heading (`#/settings/rules`, `#/settings/classifiers`,
  `#/settings/guardrails`), and the review bots are a section of Review bots and merging
  (`#/settings/merging`), so the duplicate Review bots entry is gone. Settings' Groups is
  now Group config; the Groups view stays in Work. The old addresses `#/rules`,
  `#/classifiers`, `#/guardrails` and `#/review-bots` open the new pages, and the palette
  still goes to each. See [docs/web.md](docs/web.md#the-sidebar).
- CI: `require-approval` reads the group's `KELPIE_GITLAB_TOKEN` first and falls back to `APPROVAL_CHECK_TOKEN`, so one group variable serves Kelpie and the approval check; the 401 message names whichever token was used.
- **Projects are now groups.** A Shepherd project (a named set of repos with a brief, a
  budget and intake rules) is a **group**: GitLab calls every repo a project, so the old
  name confused people. A group need not match a group on the forge. Config `groups:`
  replaces `projects:`, the web UI's Projects page is Groups (`#/groups`), the Board's
  view is By group, the repos in no group show as Ungrouped, and Crook's layer between
  workspace and repo is `group`. A brief kept as a file defaults to
  `groups/{name}/brief.md`. The store's migration renames the brief table and a request's
  group columns and keeps every row; an older binary refuses the store afterwards. A
  tenant's settings stored under `projects` are renamed to `groups` when the daemon
  starts, as a save by `shepherd`. See [docs/groups.md](docs/groups.md) and
  [docs/web-groups.md](docs/web-groups.md).

- The store can be seen as one tenant (`ForTenant`): every read and write of that view touches
  only the tenant's rows, another tenant's row reads as missing, another tenant's id written
  into a reference (a run's parent, a request's target, a reservation's lane) is refused, and
  a key or path another tenant holds is a conflict, never taken over. `ForTenant` refuses a
  tenant id of 0 or less, so an unset tenant never sees every tenant. Nothing uses a tenant's
  view yet, so nothing changes in use; a leak suite checks every store method and every
  reference column, and fails for a new one it does not cover.
- The owner account is now user `owner`. The store's migration makes it the owner of the
  `default` tenant and keeps its password, factor, recovery codes, device tokens and
  sessions, so nobody signs in again. A daemon one release older refuses the store afterwards.
- The store records which tenant each row belongs to. Every store has one tenant,
  `default`, and every existing row moves into it when the daemon upgrades, so nothing
  changes in use. An older binary refuses to open the store afterwards, as with any new
  migration: back up `shepherd.db` before upgrading if you might go back.
- The Kubernetes manifests in `deploy/kubernetes/` are replaced by the Helm chart. The
  pod, its probes and its credential handling are unchanged; the labels now carry the
  release name (`app.kubernetes.io/instance`), so an existing install is replaced rather
  than upgraded in place, keeping its data claim: see
  [Moving from the old manifests](docs/kubernetes.md#moving-from-the-old-manifests).

### Fixed

- The front desk can fix a lane's scope on a worker. `lane_widen` and `lane_narrow` go to
  the lane's own worker on a controller, and a worker serves them as link actions, in the
  caller's tenant, with the same checks as on its own desk (widening still needs a turn the
  person started and their answered decision). `lane_narrow` now works from the desk at all:
  it calls a new narrow route instead of the operator's rescope. A widen refused by a lane
  that may be finished (its merge request recorded as merged, or a commit made on its
  branch already in its base) says so and names the lane to close. The desk is told to read the files and lines a
  document cites before opening lanes from it, scope each lane to those files plus their
  tests, and say the scope it chose. See [docs/desk.md](docs/desk.md#scoping-a-lane-from-a-document).
- An OpenCode lane can run a gate that chains commands. OpenCode judges each part of a
  command split at `&&`, `||` and `;`, so a gate such as `make lint && make test` was always
  refused; each part is now allowed exactly as written, as well as the whole. A brief with
  Shepherd's tools says that the gate tool runs the gate when the shell refuses it.
- `shepherd init` in a folder with no git repo below it says how to give Shepherd one:
  clone a repo there, run init in the folder that holds your repos, or `shepherd repo add`
  once a workspace exists.
- A controller installed with the Helm chart can enrol workers without a config edit. The
  chart's new `seed.clusterRole` value (default `controller`) sets `SHEPHERD_CLUSTER_ROLE`,
  and the image's entrypoint then seeds `cluster.role: controller` into a new home's
  `config.yaml`. A home seeded earlier keeps its file: add the role by hand, as
  [docs/kubernetes.md](docs/kubernetes.md) says.
- `shepherd daemon restart` no longer reports a failure while the new daemon is still
  migrating its store. A starting daemon writes `daemon.starting` in the home (its pid and
  what it is doing, such as "migrating the store (step 2 of 3)"), refreshed every few
  seconds, until its runtime file is written; a command waiting for it keeps waiting while
  that process lives and the file stays fresh, up to 30 minutes, prints what it waits for,
  and does not start a second daemon meanwhile. A file left by a killed daemon goes stale
  within 30 seconds and is ignored.
- `shepherd daemon restart` with the daemon registered with launchd or systemd no longer
  reports "started the daemon (through launchd) but it did not answer" for a new daemon
  that comes up healthy a few seconds later. `daemon stop` returned once the old daemon
  removed its runtime file, while its process was still closing its store; the manager,
  asked to start the service then, found it running and did nothing, and the daemon came
  back only if the manager restarted it after its throttle. Stop now also waits for the
  process to end. A start through the manager also keeps waiting, past the usual 10
  seconds and up to 2 minutes, while launchd or systemd reports the daemon's process
  running or a start of it scheduled, which covers the time before the daemon writes
  `daemon.starting`, and says so.
- Replacing the binary never rewrites it in place, which on macOS gets the next run of it
  killed (the old code signature stays cached). `shepherd update upgrade` keeps the
  previous binary as a new file, the install script and `make install` clear a leftover
  temporary file first, and [docs/INSTALL.md](docs/INSTALL.md) installs and upgrades by
  hand with a rename instead of a copy over the old file.
- `shepherd --worker NAME lane ship`, `lane gate` and `run fix` go through the worker. They
  wait as long as a gate may take on a client of their own, which dropped the worker and
  sent the request to the controller itself. That client now also keeps a hosted daemon's
  transport and its sign-in message.
- The Helm chart refuses an `image.tag` that is not text, saying to quote it, instead of
  rendering an image name the cluster cannot pull. A development image's sha tag can be all
  digits, which YAML and `--set` read as a number. `bin/deploy-hosted.sh` now passes the tag
  with `--set-string`.
- The Helm chart's first start works on an empty volume. Its directory step mounted the volume at
  `/data`, where the image's own `/data/home` and `/data/workspace` volumes hid it, so the
  directories were never made on the volume and the daemon could not write its home. The step now
  mounts the volume at `/volume`, and replaces an empty directory left behind by such a start.
- The daemon now serves the desk chat's attachment routes, so uploading an image no longer
  answers "no endpoint POST /v1/desk/attachments", and it runs the lane-stall check every
  five minutes. The check's state is held on the server, not in a package-level map.
- Answering a decision continues the asking run once. The direct answer and the sweep that
  runs when a run ends could both deliver it, starting two follow-up runs. Delivery is now
  serialized and skipped once an answer run is recorded, and a failed write of that record
  is retried without starting the run again. A daemon that dies between starting the
  continuation and recording it can still repeat it on its next start.
- `make clean` removes only build outputs: `bin/shepherd`, `dist/`, `web/dist` and the
  embedded web UI. It no longer deletes the tracked scripts in `bin/` such as
  `bin/install.sh` and `bin/promote.sh`.
- A lane closes even when its worktree folder is missing, or exists but is not a git
  checkout. A missing folder is pruned from git's record, and a folder with no checkout
  is left in place and named in the close's result, while the branch and the lane close
  as usual.

### Interface changes

- Desk events: a `turn_end` event may carry `labels` (`groups`, `repos`, `lanes`,
  `workers`), stored by migration 52. `POST /v1/questions/{id}/answer` takes `answer`, the
  person's words, from a client other than the desk.
- Desk questions: `POST /v1/questions` and `shepherd question open` take `options`
  (`--option`, repeatable, at most 12) and `recommendation`, and so does the MCP tool
  `question_open`; a question carries `options`, `recommendation`, `answer` and `auto`.
  `shepherd question list` names each question `Q<id>` and lists its options and answer.
  The feed has two new kinds and events, `question_asked` and `question_answered`.
- HTTP `POST /v1/lanes/{id}/narrow` (body `drop`, `to`) shrinks a lane's own scope; it is
  open to the desk, and `shepherd lane narrow` calls it. A worker serves it and
  `POST /v1/lanes/{id}/widen` as link actions.
- Groups: config `groups:` replaces `projects:`, which is still read for one release with a
  warning naming `groups:`; setting both is an error. A tenant's settings take `groups`
  likewise, and an op on `projects.*` writes `groups.*`. `brief_source` with no `path`
  still reads `projects/{name}/brief.md` while `groups/{name}/brief.md` has no file. HTTP
  `/v1/groups`, `/v1/groups/{name}`, `/brief`, `/brief/draft`, `/brief/approve` and
  `/work` replace `/v1/projects...`, which still answer for one release with
  `Deprecation: true` and a `Link` to the new path; bodies carry `groups` and `group`
  beside the old `projects` and `project`, and a request's `group` and `from_group`
  replace `project` and `from_project`. A budget line's kind is `group` and its key
  `groups.<name>.budget`; a repo named only by a group has state `group only`. The web
  UI's `#/projects` addresses, History's `project` filter and a Settings scope
  `project:<name>` redirect. The chat dock's saved `dock.group` value `project` is read as
  `group`. The old names go in the next release.
- CLI: `shepherd feed` (new). MCP: the `feed_recent` operator tool (new).
- Cluster: a worker's `act` capability takes two more actions, `POST /v1/lanes/{id}/close`
  and `POST /v1/lanes/{id}/ship`. An older worker refuses them with 403.
- CLI: `shepherd user` (new), and `shepherd login --user`.
- HTTP API: `GET` and `POST /v1/users`, and `POST /v1/users/{name}/password`, `/role`,
  `/signout` and `/remove`, operator only, on loopback. `POST /v1/web/login` and
  `POST /v1/device/login` take an optional `user`. `GET /v1/web/session` answers `user`,
  the signed-in user's name, for a browser session on the public listener.
- Cluster: the hub is now the **controller** and its members are **workers**, in config,
  commands, the HTTP API and the web UI. Config `cluster.role: controller` and
  `cluster.controller` replace `role: hub` and `cluster.hub`; the old names are still read,
  each with a config warning, and setting `cluster.hub` and `cluster.controller` to
  different addresses is an error. CLI `shepherd worker add | list | revoke | remove |
  confirm` replaces `shepherd member ...`, which still works, hidden, after a note on
  stderr. HTTP `GET /v1/cluster` answers `role` `controller` or `worker` and lists
  `workers` (was `members`), and the link view's `hub*` fields are now `controller*`;
  management moves to `/v1/cluster/workers...`, with `/v1/cluster/members...` still served
  for one release. The enrolment answer carries `controller_daemon_id` beside
  `hub_daemon_id`, and the link's frames are unchanged, so daemons on either side of the
  rename still enrol and link. Settings shows Workers. See [docs/cluster.md](docs/cluster.md).

## [0.0.0-test.1] - 2026-11-22

Dry run of the release pipeline; not a release.

## [0.6.0-beta.1] - 2026-10-23

Keep-going mode now starts approved work itself, Crook keeps a log of every verdict that
you can query, a new upkeep pass (Muster) tidies what has gone stale, lanes can set
approved check files aside, and merge rules can run in shadow mode. Follow-through can
defer to an external owner and escalates to Claude when a round does not close. Nothing is
removed and no existing use breaks; the new config keys, routes, commands and tools are
additive. The longer form is in [docs/releases/0.6.0-beta.1.md](docs/releases/0.6.0-beta.1.md).

### Added

- Keep-going mode starts approved work itself. The daemon continues approved items whose
  lane never ran or whose last run a crash interrupted, then starts approved items with no
  lane, in rank order, until the run slots are full. A new lane takes the scope named by
  its item's plan document; an item whose plan names no scope, or that has neither a plan
  nor an acceptance line, is held and the feed says so. Every start passes the same gate as
  the desk's, and `shepherd keep-going status` ends with a summary of what the mode did.
  The drive never answers a decision, approves, merges, pushes for a person, tags,
  releases or deploys. See [docs/keep-going.md](docs/keep-going.md).
- Crook keeps a verdict log. Every verdict a call site acts on is stored with the rule that
  decided, its stage, the actor and a redacted reason. `shepherd crook why <id>`,
  `crook why run <id>`, `crook why lane <name>`, `crook log` and `crook rules` read it, and
  all take `--json`. Crook also loads rule files and layers. See
  [docs/crook-why.md](docs/crook-why.md).
- Merge rules in shadow mode. A repo can have a merge rule in `.shepherd/rules/<id>.md`;
  in shadow mode Shepherd works out what the rule would have done for each open lane merge
  request and records it, and the person still merges. `shepherd crook shadow` and the
  `crook_shadow` tool read the record, and `crook rules` counts shadow rows apart. Shadow
  mode never merges, approves, retries a job or posts. The daemon's forge watcher runs the
  pass for each open lane merge request, apart from the poll, and records an outcome row
  when the person merges; a failed pass records nothing. Going live is not built. See
  [docs/merge-rules.md](docs/merge-rules.md).
- Checks first. A lane can set approved check files apart: the person approves them with
  `checks.approve`, they are left out of a build lane's scope, and `checks.release` frees
  them. Opening, rescoping, pushing and shipping respect the set, and `lane ship` refuses a
  branch that changes approved check files. Lane views list the excluded files, and
  approving or releasing checks appears in the feed.
- Muster, an upkeep pass on the watcher's tick. It looks over artifacts, lanes, runs,
  next-up items, questions and decisions for what has gone stale, tidies what is safe and
  can be undone, and raises a finding for the rest. Each finding and fix is a row in the
  muster log, and an applied fix can be undone for a number of days. Its routes, CLI and
  web screens are not built yet. See [docs/muster.md](docs/muster.md).
- Follow-through by an external owner. A repo can name another service as the owner of a
  merge request's failed pipelines and review threads. Shepherd stands back, and takes the
  work over if the owner stays silent past `patience` or says `Unfixed:`.
- Follow-through escalates to Claude. When a follow-up round on a merge request, run by a
  cheaper model or another agent, does not close the open items, the next round runs on
  Claude Code, resuming the lane's Claude session when there is one. The first round is
  never escalated. If Claude Code is not installed, the round stays with the usual agent,
  and a skipped escalation says why. Set `watch.escalate: false` to keep every round on
  the same agent. See [docs/follow-through.md](docs/follow-through.md).
- `shepherd next list` filters by repo, topic, state and text. `--topic` matches a
  conversation topic and refuses an ambiguous title, and `--state` fetches dropped and
  done items.
- The desk's `run_stop` tool takes `for_restart`, which hurries a drain. A run stopped that
  way is continued after the restart; the CLI says when `--for-restart` is used with no
  drain under way and falls back to a plain stop.
- Web UI: one error, loading and empty state across the views, with a working Retry on the
  reads that can reload and a back link on the error state.
- Web UI: the side panel has panes for a routing request and a next-up item, and the
  Forge watcher card on the daemon status page names the forges the watcher can read and
  how often it polls, or says polling is off.
- Agents are told in every brief never to skip git hooks. Claude Code runs
  deny `--no-verify`, `commit -n` and `core.hooksPath` overrides by pattern, and Copilot
  runs deny them where they follow the subcommand (Copilot matches command prefixes, so
  a flag placed last gets through); the pre-push
  hook no longer suggests `git push --no-verify` to an agent's run, and a run seen
  skipping hooks is flagged once in the feed. These stay cooperative guards, not a
  boundary.

### Changed

- Approving and releasing checks, and lane rescoping, fail closed on lookup and git errors,
  and the feed text for check approvals and releases is redacted.
- The forge reader looks for the renamed AI review job when it retries an approval.
- Documentation: merging follows each repo's merge rule.
- `make check` runs the web checks as well as the Go checks, skipping them where npm is
  missing or CI runs them apart.

### Fixed

- An answer to a decision whose asking run has been superseded continues the lane's
  latest run's session instead of reviving the old conversation.
- A thread reply to a desk question closes it, in order with skips and answers.
- Crook writes verdicts in the background, logs an identical hold or refusal at most once a
  minute, and ends a path at its stage. Rule loading refuses class matchers where classes
  are unknown, folds case in the rules-folder floor, and skips symlinked rule files and
  folders.
- Keep-going: a lane whose item link failed is taken up, a start counts only after the run
  starts, drive lanes are scoped by plan, and a refused start closes its lane.
- Artifacts: declared screenshots over 10 MiB survive a lane closing, and the no-copy feed
  line is written only after a close succeeds and is worded neutrally.
- Muster asks about a running run with no pid, keeps a decision whose run cannot be read,
  clears findings only for checks that finished, and leaves artifacts alone when the
  worktree is missing. Scope offers need a widening verb and safe paths.
- Rescope works for a repo whose directory is gone, and returns the error when the repo's
  files cannot be listed.
- Shadow reads say when they hit the row cap and count `merged_after` for any verdict, and
  a shadow row whose write failed is retried, with one feed line per head.
- Follow-through: an owner's `Unfixed:` thread is taken at once on first sight, and the
  authors clear when a repo returns to `shepherd`.

### Interface changes

- Config: a `muster:` section with `stale_days` (3, 0 turns the check off), `batch_days`
  (3), `digest_days` (3), `skip_days` (7) and `undo_days` (7); negative values are refused.
  Under `defaults:` or a repo's `watch:`, `follow_through:` with `owner` (`shepherd` or
  `external`), `name`, `patience` (30m) and `author` (required with `owner: external`).
- Rule files: `.shepherd/rules/<id>.md` with `kind: merge`, `mode: shadow` and `require:`
  conditions.
- HTTP API: new routes `/v1/checks`, `/v1/crook/verdicts` and `/v1/crook/rules`.
- CLI: `shepherd crook why`, `crook log`, `crook rules` and `crook shadow`; `shepherd next
  list` filters; `run stop --for-restart` falls back to a plain stop with no drain.
- MCP tools: new `crook_why` and `crook_shadow`; `run_stop` gains `for_restart`.
- Feed: new kinds `checks_approved` and `checks_released`.
- Config: `watch.escalate` (default on) keeps follow-through rounds on one agent when set
  to `false`.
- Status detail (HTTP API and web): the forge watcher reports `poll_seconds`, `forges` and
  `off`.
- Store: three appended migrations add the Crook verdict log, the Muster log and the
  approved check files. An older binary refuses a store migrated by a newer one, so going
  back a version can mean a fresh store.

## [0.5.0-beta.2] - 2026-10-19

A fix release for 0.5.0-beta.1. The web UI no longer shows a blank page when a merged
lane is held open by files waiting on a decision, and the counts in the window title,
favicon, Board and Next up now agree with Waiting on you. It also adds auto-widen (off
unless a repo turns it on) and project grouping in the `shepherd chat` dock.

### Fixed

- Web UI: a waiting item of kind `artifact` (a merged lane held open by undecided files),
  or any kind the page does not know, no longer blanks every page. Such items list in the
  Inbox under To tidy, and unknown kinds show a neutral mark in the status counts.
- Web UI: the window title, favicon, and the Board and Next up Needs counts follow the
  Waiting on you count.

### Added

- Auto-widen: a repo can let Shepherd widen a lane's scope by rule, for a small request
  that names exact files near the lane's work, instead of asking the person. It is off
  unless the repo sets `widen: auto`; protected paths (gate files, secrets and any listed
  globs) are never widened by rule. Each auto-widen is a feed item and is listed in the
  merge request description. See `docs/config.md`.
- `shepherd chat`: the dock names a lane's project (`shop/feat-login`) when more than one
  project has items. `/dock` opens the whole dock, and `/group` or `p` there groups it by
  project with a summary line each; the choice and the folded projects are remembered.
  A project at 80% of its budget cap, or at a hard cap that holds runs, gets a dock row.

### Interface changes

- Config: new keys `widen` (`human` by default, or `auto`), `widen_max_files`
  (3), `widen_cap` (3) and `widen_protected`, under `defaults` or a repo.
- Settings: the daemon accepts two new keys, `dock.group` and `dock.collapsed`.

## [0.5.0-beta.1] - 2026-10-17

A beta of uBixShepherd with a redesigned web UI built from one design system, a
keep-going mode that lets the front desk carry on with what is already approved, files
that agents produce kept as artifacts, restarts that drain running agents and continue
them, runs that stop without finishing continued once, a Waiting on you list that also
shows blocked lanes and unapplied scope widenings, tracked questions from the desk to the
person, review threads handed back to a lane's agent, GitLab links in reports, and a
daemon upgrade from the update notice. Nothing is removed or changed incompatibly. See
Known limits at the end of this section for what is not built yet.

### Interface changes

- Keep-going mode: new routes `GET /v1/keep-going?workspace_id=N` and `POST /v1/keep-going`,
  the command `shepherd keep-going on [--cap USD] [--runs N] [--idle HOURS]`, `off` and
  `status`, the MCP tool `keep_going` (`on`, `off`, `status`) and `/keep-going on|off` in
  `shepherd chat`. A new `keep_going` section in `config.yaml` takes `cap` (default 5
  dollars), `max_runs` (2), `idle_hours` (4), `day_end` (local midnight, `HH:MM`) and
  `lane_starts` (3 a lane a day). A person-started turn, the CLI and the web UI are not
  limited by it; an event-turn desk that opens a lane, starts or continues a run or takes
  a fix is refused with a 403 and its reason when the mode is off or a limit is reached.
  An appended store migration adds the mode's row and per-lane start counts.
- `GET /v1/waiting` gains kinds `blocked` (an open lane whose last run reported blocked,
  with no run going) and `scope` (an answered scope-widening decision the lane's scope
  does not yet cover), both with action `open`. An approved Next-up item whose lane closed
  without a merge is listed too.
- New routes `GET|POST /v1/questions`, `POST /v1/questions/{id}/answer` and `/skip`, with
  MCP tools `question_open`, `question_answer` and `question_list` and the command
  `shepherd question`. `POST /v1/desk/turn` takes `reply_to`. `GET /v1/waiting` gains kind
  `question` and `counts.questions`.
- New route `POST /v1/update/upgrade`, an `upgrade` object in `GET /v1/update`, the
  commands `shepherd update upgrade [--now]` and `/update upgrade [now]`, and config key
  `update.auto` (default `false`).
- `next_add` from the front desk now stores source `chat`, and takes `propose` (with
  `shepherd next add --propose`, desk only) to put an item up for approval as before.
- New config keys `watch.fix_tries` (default 2, `0` off) and `watch.review_threads`
  (default on), under `defaults` or a repo. The fix budget is now shared by failed
  pipelines and review threads.
- New command `shepherd links` and MCP tool `links_thread`, which turn a discussion id
  into its note URL.
- New route `GET /v1/lanes/{id}/files?path=&ref=`, a read-only listing of a directory or
  one file (up to 1 MiB inline, larger and binary files are listed without data) of the
  lane's worktree, or of a ref in its repo.
- Artifacts: new routes `GET /v1/artifacts`, `GET /v1/artifacts/{id}`,
  `GET /v1/lanes/{id}/artifacts`, `POST /v1/runs/{id}/artifacts` (the run's own token
  only), a snapshot content route, and routes to move an artifact to keep, discard, pin
  and edit its intent (the web and the operator only). New command `shepherd worker
  artifact PATH`, `shepherd artifact gc`, the MCP tool `artifact`, the desk tools
  `artifact_list` and `artifact_read`, `--artifact` on `ask-human`, and the feed kind
  `artifact`. New config keys `artifacts.keep_days` (30) and `artifacts.cap_mb` (500).
- `POST /v1/desk/turn` takes a structured `about` (what the person's message is about),
  which the web's context composer sends.
- `shepherd daemon restart --drain [--timeout 10m]`; `make install` uses it, and
  `DRAIN_TIMEOUT` sets how long it waits. Runs gain a `reason` column and a new
  `held_starts` table keeps starts held during a drain.
- New config keys: `max_runs` under `defaults` or a repo (a cap on agents running in one
  repo; `daemon.max_runs` stays the machine's cap), `next.expire_days` (days a proposed
  Next-up item may wait), and `autonomy.tag: agent` with `autonomy.push: shepherd`, under
  which Shepherd pushes a release tag the lane's agent reserved. New command `shepherd
  workspace rename` and MCP tool `workspace_rename`.
- Next-up items gain `done_when` and `depends_on`, and suggestions appear in Waiting on you.
- Appended store migrations add `lane_forge.threads_seen`, the artifact tables, the
  `held_starts` table and the run `reason` column, and relabel planned `desk` items as
  `chat`. They apply when the daemon starts, and a binary refuses a store
  migrated by a newer one.

### Added

- **Keep-going mode lets the front desk carry on with what is already approved.** Until
  now every `[Shepherd]` event turn told the desk not to start work it had not been asked
  for, so it reported and waited even when the next step was obvious. With the mode on,
  the desk may start the next approved Next-up item, continue an approved next step and
  follow up a failed pipeline, within limits the daemon enforces and not the prompt: a
  spend cap, concurrent runs, idle time, end of day and starts per lane per day. It
  turns itself off when a limit is reached and records why. It never answers a decision,
  approves, merges, tags or deploys, and only the person turns it on. The mode is per
  workspace, lives in the store and survives a restart. The desk's "do not start new
  work" sentence now comes from one function that reads the flag. The web has a switch and the
  feed has a `keep_going` kind, and an alert is posted once when a stall leaves approved
  items unstarted. Known limits below says what the mode does not do yet. See [docs/keep-going.md](docs/keep-going.md).
- **Waiting on you lists blocked lanes and unapplied scope widenings.** A lane whose last
  run reported blocked, an answered scope-widening decision the lane's scope does not
  cover, and an approved Next-up item whose lane closed without a merge now wait on the
  person. A merge request the forge merged never lists, whatever its pipeline status. See
  [docs/waiting-on-you.md](docs/waiting-on-you.md).
- Clickable GitLab links in reports: agents' briefs and the desk's instruction require links for merge requests, pipelines, jobs and review threads (a thread links to its first note), Shepherd's own watcher messages emit them, and `shepherd links` (MCP tool `links_thread`) turns a discussion id into its note URL. See [docs/links.md](docs/links.md).
- **Shepherd sends unresolved review threads back to the lane's agent, and the fix budget
  is configurable.** The watcher reads an open lane merge request's unresolved threads
  and continues the agent with each thread's id, file and line and text, once per thread
  (remembered across restarts). It shares one per-request budget with failed pipelines,
  now `watch.fix_tries` (default 2, `0` off) under `defaults` or a repo, with
  `watch.review_threads: false` to stop thread handoff. A failure of the `require-approval`
  job alone is never handed to an agent: it waits for a human reviewer. A migration adds
  `lane_forge.threads_seen`. See the README's "Watching the forge".
- **Work the desk registers from chat is marked as coming from chat and does not wait on
  you.** `next_add` from the front desk now stores source `chat`: the item shows as planned
  with a "chat" badge in Next up and is left out of "Waiting on you". The new `propose`
  option on `next_add` (and `shepherd next add --propose`, desk only) puts an item up for
  approval as before. A migration relabels planned `desk` items already on the list as
  `chat`. See [docs/backlog-next.md](docs/backlog-next.md).
- **The front desk's questions to you are tracked and cannot be missed.** The desk marks a
  question with the new `question_open` tool when a reply asks you something; it then waits
  in the "Waiting on you" list as kind `question`, in the header, the dock and the desk's
  `[Waiting on you (N)]` line. The header counter has up and down arrows that step through
  everything waiting and scroll to and highlight it in the thread. A question's message
  shows "Reply here" (an inline reply linked to the question) and "Skip". The desk marks
  one answered with `question_answer` when a main-chat reply plainly covers it. See
  [docs/desk-questions.md](docs/desk-questions.md). **Interface changes:** new routes
  `GET|POST /v1/questions`, `POST /v1/questions/{id}/answer` and `/skip`, `reply_to` on
  `POST /v1/desk/turn`, kind `question` and `counts.questions` in `GET /v1/waiting`, MCP
  tools `question_open`, `question_answer` and `question_list`, and `shepherd question`.
- **Fenced code blocks in the web chat have a copy button.** Each block in a desk or agent
  message gets an icon button in its top-right corner that copies the block's text exactly,
  over plain http too, and shows a check for a moment. Inline code is unchanged.
- **The update notice can upgrade the daemon in one click, and the daemon can do it by
  itself.** The notice in the web UI gains an Upgrade button, `shepherd update upgrade
  [--now]` and `/update upgrade [now]` in `shepherd chat` do the same. The daemon downloads
  the release archive for its platform, checks it against the release's `SHA256SUMS`,
  proves the new binary runs, keeps the old one as `shepherd.previous`, swaps it in, and
  restarts onto it at the first moment no agent is running (or at once with `--now`,
  "Restart now", which interrupts them). A new binary that does not stay up is replaced
  by the previous one on the next start. Homebrew, `go install` and source installs are
  not replaced: the notice says what to run. New opt-in setting `update.auto` (default
  `false`) installs a newer release without a click. **Interface changes:** new route
  `POST /v1/update/upgrade`, an `upgrade` object in `GET /v1/update`, config key
  `update.auto`. See [docs/update-check.md](docs/update-check.md#upgrading).

- **Next-up items that wait on the person's approval are counted where decisions are.**
  An item the desk or an agent proposed, still planned and not started, no longer sits on
  the list unseen: the terminal dock's counts row shows "N Next-up to approve (/next)", the
  web header's Next up link carries a count badge, and the summary that seeds a new desk
  session says "N Next-up items wait on your approval" with each item, after the waiting
  decisions. `shepherd chat` gains `/next`, which lists them. Nothing is added to the API:
  the count comes from the existing `GET /v1/next`.

- **The web UI is redesigned from one design system.** Every page is rebuilt from shared
  parts with `--sh-*` tokens in light and dark themes, in IBM Plex Sans and Mono. The
  layout is a sidebar, a main body and a side panel: selecting a row opens it in the side
  panel without leaving the list, every panel offers "Open as page", and a draggable
  divider keeps at least 40 characters for the main body and is remembered per view. The
  sidebar shows status counts that stay visible at zero, the footer says in words whether
  the daemon is reachable, lists take `j`, `k` and Enter, `]` jumps to the next item
  waiting on you, and Cmd+K opens a command palette. Settings never save by themselves.
- **Conversation is the home page.** The desk's messages open with "Needs you:" or
  "Nothing needs you" and no longer paste the waiting line. "Show work" folds the tool
  calls, "Since you were away" marks what happened while the page was closed, decisions
  show full width with their options, and a context composer says what a reply is about.
- **Inbox, with an approval panel for merge requests.** Everything waiting on the person in
  one list. A merge request opens in an approval panel, with the ship action for repos set
  to `push: shepherd`; the AI review row is a placeholder (see Known limits).
- **Board, with lane detail as a panel or a page.** Lanes grouped by state, with gate and
  merge request badges. A lane's header and tabs are Overview, Changes, Artifacts,
  Conversation, Runs and Files.
- **A read-only Files view.** Browse a lane's worktree or a ref through the new files
  endpoint; binary and oversized files are named without their content.
- **Artifacts, Runs, Timeline, History, Next up, Projects, Rules, Usage, Settings and
  Status views.** Artifacts lists agents' files; Runs has the run log; Timeline is a
  Gantt; History lists past work; Next up is rebuilt with an inline detail panel, drag
  reordering and keyboard moves; Projects shows each repo; Rules shows the config; Usage
  shows spend with estimates marked; Settings stages edits, shows a diff of the config,
  marks risky lines and asks before saving them; Status shows the daemon.
- **Agents' files are kept as artifacts.** An agent declares a file with `shepherd worker
  artifact` (or the `artifact` tool), and a run's end records files matching the repo's
  artifact globs and everything under `.shepherd/artifacts/`, which Shepherd adds to the
  repo's `info/exclude`. Content is snapshotted, redacted, to `~/.shepherd/artifacts/`
  with versions, so a file survives its worktree. Closing a lane names the files to keep
  or discard, a merged lane held open by undecided files waits on the person, and
  retention is `artifacts.keep_days` and `artifacts.cap_mb`. The desk can list and read
  them. The brief tells agents about the tool.
- **Restarts drain running agents, start the new daemon whatever the timing and continue
  the runs they cut off.** `shepherd daemon restart --drain` holds new starts (with the
  reason "Shepherd is restarting"), waits for running agents, and at the timeout stops
  the rest gracefully with their sessions kept. The new daemon continues each such run
  once and starts what was held, and a crash-interrupted run is left alone. Only the runs
  the drain itself stops are continued: those it stops at its deadline, and those a
  shutdown stops while the drain is under way. Any stop made during a drain by a person
  or the desk stays stopped. The restart starts a new daemon even if the old one was
  stopped under it, saying why when it cannot.
- **A run that stops without finishing is continued once, then fails.** An exit with
  uncommitted changes and no commit (or, for OpenCode, no change at all) that did not
  ask or report is continued once in its session; a second such end fails with "ended
  twice without finishing".
- **Per-repo run cap, release tags pushed for `push: shepherd` repos, and workspace
  rename.** See the interface changes above.
- **Next-up items are guarded and settle themselves.** An item's agent is told to check
  whether the work has landed and report `ALREADY DONE:` if so, leaving Shepherd to offer
  the person a mark-done; the watcher finishes an item when the forge reports its lane
  merged, and a lane close takes the forge's word for a squash merge. A proposed item
  expires after `next.expire_days`.
- **Review threads are fixed, answered and resolved by the agent.** The hand-back tells
  the agent to push its fix, reply with the commit link and resolve the thread, or reply
  "Dismissed: reason" and leave it open; a thread still open without a reply goes back
  once more within `watch.fix_tries`. An AI review job that reports unreviewed is retried
  once, then reported as "no automated review".
- **OpenCode's brief note depends on the model.** A local model keeps the small-model
  limits; a hosted one gets the standard rules, tests included. Every run gets the
  tool-calling guidance and the commit-as-you-go rule.
- **The keep-going checks are tests,** KEEP-C-01 to C-12 in the daemon package, and the
  `check-keep-going` target fails if they do not build.
- **The docs move.** The vision, design, plans, roadmap and audits are no longer in this
  repo; `docs/` holds user and contributor docs for what has shipped.

### Fixed

- **The web Backlog and board no longer hide a lane whose open merge request has no
  pipeline.** Only a queued or running pipeline counts as waiting on the forge. A merge
  request with no pipeline (a repo whose CI skips the branch), or with a canceled, skipped
  or unknown one, now shows under "To review" so the person sees it is waiting on them.

### Known limits

- The AI review row has no data feed yet: it shows "unreviewed" every time.
- Merges by rule and the Revert link are not built. A repo's merges are made by the
  person or by an agent with `autonomy.merge: agent`; merge rules come later.
- The Rules view shows the config and empty states until the rule engine lands.
- A stop made at the desk during a drain is not continued after the restart.
- A screenshot declared as an artifact can be lost when its lane closes.
- The keep-going drive is not built: with the mode on, the desk acts on events within the
  limits, but keep going does not start work by itself.

## [0.4.0-beta.1] - 2026-10-12

A beta of uBixShepherd that shows each lane's gate result in the web UI, files the
person's turns under topics, and lets the front desk widen a lane's scope once the person
has approved it. No interface is removed or changed incompatibly.

### Changed

- **The daemon files each of the person's turns under a topic before the front desk sees
  it.** In order: the topic the person wrote from in the web thread (the web sends it as
  `topic_id` on `POST /v1/desk/turn`); else the one open topic of a lane, run, decision,
  request or merge request the message names (`run 12`, `decision 4`, `!158`, a lane's
  name), and none when the things named are in different topics; else the topic of the
  person's last turn. Cleared topics are never chosen. The turn's header tells the desk
  which, and not to file it again. The desk can still re-file the turn with `topic_set`
  when the person clearly changes the subject.
- **A hosted OpenCode run's cost is shown as an estimate.** OpenCode prices a step from its
  own table, and OpenRouter's billed `usage.cost` never reaches its events, so the figure
  can be several times low. Runs and usage records gain `cost_estimated` (an appended
  migration, which also marks earlier hosted OpenCode runs), the run history and usage
  totals say how much of their dollars is an estimate (`estimated_usd`), and the web shows
  `~$0.05` with a tooltip, "cost unknown" for a hosted run that reported none and "local, no
  cost" for a local model. The figure itself is unchanged.
- **The front desk files its turns under topics without being told their ids.** `topic_set`
  with only an `id`, or a new `title`, files the turn in progress: the daemon knows the turn
  the desk's token was minted for. The desk may file only its own turn. A turn Shepherd
  starts for a run, decision or request already in a topic is filed under that topic, and
  the desk is told which; a lane with no link takes the topic of its next-up item or of a
  run tied to it. `topic_set` takes a lane by name (with `repo`) as well as by id, and `lane
  open` and `lane list` show the lane id. No schema change.

### Added

- **`lane_widen` and `shepherd lane widen`: the desk widens a lane's scope once the person
   has approved it in a decision.** The tool adds globs to an open lane on the strength of an
   answered decision raised by one of the lane's runs, only in a turn the person started (the
   rule `decision_answer` follows). A glob another open lane holds is refused, naming that
   lane, as for `lane_open`. Each change is logged and put in the feed. This adds the route
   `POST /v1/lanes/{id}/widen` and the MCP tool `lane_widen`; `lane scope` is unchanged.
- **Settings: the Web section with `editor_url`.** `web.editor_url` now appears in the
   Settings form as "Editor link", a URL template where `{path}` is the file's absolute path
   and `{line}` is optional. The default is `vscode://file/{path}`. Validated at load,
   following the same scheme rules the page already enforces.
- **A gate badge in the web UI, and a run-narrowed Changes section.** The lane page, the
  board and a project's open lanes show the lane's gate record (passed, failed, stale or
  not run), with its commit, time and command on hover. The run page gains a Changes
  section narrowed to the run with `run=<id>`; it shows the worktree's uncommitted work
  only for the lane's latest run and marks files on the run's outside list. This is the
  web step of `docs/lane-diff.md`; the daemon already served the badge.
- **The Help dialog lists `g t`,** the key for the timeline page.

### Fixed

- A lane with a running run is never judged finished. The review looked only at git state,
  so a clean lane with nothing unlanded read as finished while an agent run, such as a
  continuation of a stopped run, was still running in it. Such a lane is now judged live.
- OpenCode agents can run a repo's web tests and build: `npm *` is allowed. The repo's
  gate is allowed as written, with no wildcard, so `make check build` no longer matches
  `make check`.

### Interface changes

- New MCP tool `lane_widen` and command `shepherd lane widen`, on the new route
  `POST /v1/lanes/{id}/widen`. It is not open to an agent's worker token.
- `POST /v1/desk/turn` takes an optional `topic_id`. `topic_set` takes a lane by name (with
  `repo`) as well as by id, and files the turn in progress when given only an `id` or a
  new `title`. `lane open` and `lane list` show the lane id.
- Runs and usage records gain `cost_estimated`, and run history and usage totals gain
  `estimated_usd`. One appended store migration, which applies when the daemon starts; a
  binary refuses a store migrated by a newer one.
- `web.editor_url` is unchanged; it is now editable in the Settings form.

## [0.3.0-beta.1] - 2026-10-11

A beta of uBixShepherd that adds a Next up list for planned work, `lane diff` and a
Changes tab on the lane page, a timeline page in the web UI, and `shepherd repo
add/remove/list/scan`. No interface is removed or changed incompatibly.

### Added

- **A next-up list: `shepherd next` and the `next_list`, `next_add` and `next_update`
  tools.** Work that is planned but not being acted on now lives in the daemon's store
  (`next_items`, an appended migration), in the person's order: approved, then planned,
  then deferred. `shepherd next` lists, adds, shows, approves, defers, drops, finishes,
  moves and links items, and `shepherd next seed` adds the items `docs/backlog-next.md`
  lists. `lane open --item N` (and the `item` argument of `lane_open`) links an item to the
  lane it opens, or a lane named as the item's hint links it when exactly one matches;
  the item reads as started while the lane is open and done when its merge request
  merges. Approving, deferring, dropping, finishing and reordering are the person's: the
  daemon refuses them from the front desk outside a turn the person started, and an agent's
  token has no route. The API is `GET/POST /v1/next` and `GET/PATCH /v1/next/{id}`. The
  work-matrix read-through is a later merge request.
- **A Next up page and rail view in the web UI.** `#/next` (nav entry **Next up**, key
  `g n`) lists the items in order: approved, planned and deferred, with done and dropped
  behind a toggle. Each row shows its state, plan doc, repo, lane and merge request, and
  the first approved item with no lane carries the **next** marker. The person approves,
  defers, drops, restores, moves up or down, links to an open lane and adds items from
  the page; a refusal from the daemon shows as it came. **Start** puts "open a lane for
  item N" in the chat draft and starts nothing. The chat page's backlog rail gains a
  **Now / Next up** toggle, remembered in the browser: **Now** is the rail as it was, and
  **Next up** shows the top five approved items with Start and a link to the page.
- **`shepherd lane diff` and the `lane_diff` tool.** One read of what a lane holds against
  its base: the commits, the committed changes, uncommitted changes in the worktree and
  untracked files, each file marked inside or outside the lane's scope. `--stat` is the
  default, `--files` adds hunk headers, `--file <path>` reads one patch, `--json` prints the
  answer the daemon serves at `GET /v1/lanes/{id}/diff`. It is bounded (30 commits, 200
  files, 64 KiB per file, 256 KiB in all), redacted before it is cut, and open to the
  desk and browser sessions but not to an agent's worker token. The web Changes tab, the
  gate badge and the run view are later steps of `docs/lane-diff.md`.
- **A timeline in the web UI.** `#/timeline` (key `g t`, and a Timeline entry in the nav)
  shows the day's work at once: a track per lane grouped by repo, a bar per run coloured
  by its agent, running bars that grow with the clock and end in a pulsing cap, a lantern
  on every decision or request waiting on you, a tick for each merge, a notch on each
  failure, and a spend band against the daily budget. It has Today, Last 24 hours and Last
  7 days, an agent filter in the legend, hover and keyboard-focus details, click-through to
  the run, lane or decision, and a table view of the same runs. It is built from the live
  snapshot and the existing history endpoints, with no daemon change; the agent colours
  were checked with the dataviz validator, and the page follows the dark theme, reduced
  motion, forced colors and the narrow layout. The design is `docs/swarm-timeline.md`.
- **`shepherd repo add`, `remove`, `list` and `scan`, and `init --prune`.** Managing a repo
  no longer needs `init`. A removed repo is marked, not deleted, so its lanes, runs and
  history stay readable, and adding it again restores the same row. `init --only` now says
  it only adds and lists what it left managed; `--prune` unmanages the unlisted repos,
  refusing while a lane is open. The daemon serves them at `GET`/`POST /v1/repos` and
  `POST /v1/repos/{id}/unmanage`, with no restart.
- **A Changes tab on the web lane page.** It reads `GET /v1/lanes/{id}/diff` and opens
  each file's patch on demand. `web.editor_url` (default `vscode://file/{path}`) turns each
  file into an editor link; an empty value hides the links.
- **Gate results per commit.** Each Shepherd gate run (the end-of-run push and `lane ship`)
  is recorded with its commit, command, outcome and time (`gate_results`, an appended
  migration), and a run over uncommitted changes is skipped. Lane views and the lane diff
  carry a gate badge: passed, failed, stale or not run. The diff read takes a run, for
  that run's own start-to-end range (`lane diff --run`, `run diff <id>`, the `run`
  argument of `lane_diff`).
- **Web actions reach the front desk.** Answering a decision, stopping, continuing or
  starting a run, closing a lane, routing or closing a request, and taking or dismissing
  a fix from the web page append an action event. It shows in the thread, the history and
  other tabs, starts no turn, is redacted, and heads the desk's next turn.
- The web stub for screenshots (`web/shots`) serves `BUSY=1`, a heavy day, answers its
  history endpoints with its runs, and takes `SHOTS_PAGES` to choose pages. Shots now
  emulate reduced motion.

### Interface changes

- New commands: `shepherd next` (list, add, show, approve, defer, drop, finish, move,
  link, seed), `shepherd lane diff` (`--stat`, `--files`, `--file`, `--run`, `--json`),
  `shepherd run diff <id>`, `shepherd repo add`, `remove`, `list` and `scan`, and
  `lane open --item N`. `init --only` only adds; `--prune` unmanages the unlisted repos.
- New MCP tools: `next_list`, `next_add`, `next_update` and `lane_diff`; `lane_open`
  takes an `item` argument. `lane_diff` is not open to an agent's worker token.
- New endpoints: `GET`/`POST /v1/next`, `GET`/`PATCH /v1/next/{id}`,
  `GET /v1/lanes/{id}/diff`, `GET`/`POST /v1/repos` and `POST /v1/repos/{id}/unmanage`.
  Lane views gain a `gate` badge; the feed has action events.
- New config key `web.editor_url`, validated when the config loads.
- Two appended store migrations (`next_items`, `gate_results`); they apply when the
  daemon starts, and a binary refuses a store migrated by a newer one.

### Fixed

- OpenCode's hosted-model cost is labelled as OpenCode's own estimate, and a hosted model
  no longer gets the local endpoint's context window.
- Chat messages in the web UI use the thread column's width, and the backlog rail takes
  about 35% of the width, 18 to 30rem.

### Changed

- The docs explain the front desk and its Claude Code requirement.

## [0.2.0-beta.1] - 2026-10-11

A beta of uBixShepherd with a web UI served by the daemon, projects, standards packs,
usage stats, run diagnoses, an OpenCode agent and a front desk the daemon runs. This is
the first release published to GitHub. The `0.1.0-beta.1` section below was prepared but
never tagged, so everything it lists is part of this release too.

### Added

- **Projects.** `projects:` in `config.yaml` groups repos (a repo is in at most one
  project) with a daily or monthly budget marked `soft` or `hard`, local build caches
  and intake rules. Shepherd rolls spend up per project, holds or warns at the caps,
  and layers a project's approved brief and its caches into the text agents are given.
  A project's brief is drafted and then approved by the person. The daemon serves them
  at `/v1/projects`. A repo may be named in a project without its own `repos:` entry.
  See `docs/projects.md`.
- **The web UI grows pages.** The chat page follows the front desk with a composer,
  typed rows and decisions answered inline, and keeps a half-typed message across page
  changes. Beside it, a backlog rail lists what waits on the person or has gone quiet,
  most urgent first: needs you, broken, idle, working and to review, with today's spend
  against the budget, the forge poll's health and any quota hold in its header. Rows
  carry their age and MR and pipeline badge, dated from the lane's last activity and the
  forge's own times, and an "in thread" jump. The other pages are a Projects view (and
  a Board grouped by project, with a Work section from `docs/WORK.md`), Runs and
  history, a Usage page, a lane's whole Conversation, a Settings tab and a daemon status
  popover on the connection dot. See `docs/web-chat.md`, `docs/web-projects.md`,
  `docs/web-settings.md` and `docs/web-daemon-status.md`.
- **Settings in the web UI.** The Settings tab reads and edits `config.yaml` in place:
  per-repo overrides against the defaults, projects (add, edit, delete), a diff before
  every save, validation beside the field, a `config.yaml.bak.<time>` backup (the last
  10) and a reload of the daemon on save. It refuses to save over a file that changed
  on disk, and risky changes ask to be confirmed. A browser session may save only when
  `shepherd web --allow-settings` signed it in; otherwise the tab is read-only. See
  `docs/web-settings.md`.
- **Standards packs.** A pack is a folder of markdown rules, each with a level
  (`must` or `should`), an optional check command, `applies_to` globs and `when` tags.
  The rules that apply to a lane go into the one brief every agent gets, `plan_first`
  is part of it, and a `must` rule's check runs before a push. A repo's own standards
  win. Repo profiles gain `standards`, `standards_docs`, `standards_pack_dir` and
  `standards_when`; `shepherd standards list`, `show` and `init` inspect them, and an
  example house pack is written on first start. See `docs/standards-packs.md`.
- **Usage stats.** Each run and each front desk turn records its tokens, its largest
  context and how often the CLI compacted. `shepherd stats` (`--days`, `--from`, `--to`,
  `--json`), `GET /v1/usage`, the `usage_stats` tool, the web Usage page and a usage
  line in `shepherd run show` answer whether a larger context window is worth it.
  Claude Code and OpenCode report them; Copilot and Cursor record cost only. See
  `docs/usage-stats.md`.
- **Run diagnoses and suggested fixes.** A run that ends badly, or whose work cannot be
  pushed (gate, standards or commit rules failed, out of scope, push or merge refused,
  out of quota, hung, no change), gets a deterministic one-line diagnosis with its
  evidence and suggested fixes, shown in the feed, the CLI and the web UI. A fix runs
  an existing operation; the ones that widen what an agent may do are left to the
  person. The web UI and chat show what a running run is doing now. See
  `docs/run-failures.md`.
- **Dismiss a failed run.** `shepherd run dismiss` and `run undismiss` (and the
  `run_dismiss` and `run_undismiss` tools) take a failed or stopped run off the board
  without hiding it from history.
- **The OpenCode agent.** `shepherd lane run --agent opencode` runs OpenCode headless
  for small mechanical edits on a local model. `opencode.bin`, `opencode.endpoint`,
  `opencode.idle_timeout`, `opencode.context` and `opencode.output` configure it; a run
  that changes nothing or hangs fails with a diagnosis. Not for tests in a typed
  codebase. See `docs/opencode.md`.
- **Front desk session rotation.** The daemon's front desk ends its session past
  `desk.rotate_tokens` (default 150000) or `desk.rotate_cost`, and starts the next
  seeded with a summary Shepherd builds from its own records (`desk.summary_model`,
  `desk.summary_chars`, `desk.summary_turns`). What each tool returns to the desk is
  capped at `desk.tool_output_chars` (default 4000). A `desk_rotated` item appears in the
  feed. See `docs/desk.md`.
- **A daemon on another machine.** A named host in `~/.shepherd/hosts.yaml` is reached
  over an SSH tunnel with `--host NAME` (or `SHEPHERD_HOST`), with `--workspace` and
  `--repo` to choose what to act on; `shepherd host list` and `host check` list and
  test the hosts. The daemon stays loopback-only.
- **Chat conveniences.** Links in `shepherd chat` are clickable OSC 8 hyperlinks
  (`chat.hyperlinks`, also in Settings), and `!command` runs a shell command in the chat
  client, never by the front desk.
- **A minimum git.** The daemon refuses to start on git older than 2.31 and says so, and
  CI runs the tests on Ubuntu 22.04 (git 2.34).
- **OpenCode provider timeouts.** `opencode.request_timeout` (default 60 minutes, at
  least 1 minute, or `off`) and `opencode.chunk_timeout` (default 10 minutes, at least
  10 seconds) set the per-request and stream-chunk limits Shepherd writes when
  `opencode.endpoint` is set. These defaults raise the previous hard-coded 15 minute
  request limit and 2 minute chunk limit. `off` disables the request limit. The chunk
  limit cannot be turned off. See `docs/opencode.md`.
- **Scoped tokens.** Besides the operator token in `daemon.json`, the daemon mints a
  worker token for each agent run, passed to the agent as `SHEPHERD_TOKEN` with the API
  address in `SHEPHERD_URL`, and revoked when the run ends or the daemon restarts. A
  worker token may only report, ask the person, ask another lane, reserve and release
  its own lane's tags, read its own run and run the pre-push check. A desk role, for a
  front desk the daemon runs, gets the operator tools but may answer a decision only in
  a turn the person started.
- **The front desk in the daemon.** The daemon runs a front desk of its own, one
  conversation per workspace kept in the store, that clients follow instead of starting
  their own: `POST /v1/desk/turn`, `GET /v1/desk/stream` (server-sent events, resumable
  by sequence number), `GET /v1/desk/history`, `GET /v1/desk/status`,
  `POST /v1/desk/interrupt` and `POST /v1/desk/new`. Swarm events wake it on its own
  as the new `desk.wake` setting says (`attached`, the default, `always` or `never`),
  as one digest when nobody was attached. A turn it takes on its own cannot answer a
  decision. Each turn's own cost is recorded as `desk` spend. `shepherd chat` keeps its
  own desk for now.
- **A feed stream.** `GET /v1/feed/stream` sends the feed as server-sent events, each
  item with its event kind, resumable by id or `Last-Event-ID`, with a heartbeat every
  15 seconds and a limit on subscribers. `GET /v1/feed` is unchanged.
- **The web UI, served by the daemon.** The binary embeds the build of `web/` and the
  daemon serves it at its own address; `make build` builds it first when Node is
  installed, and a binary built without it serves a page saying how to. `shepherd web`
  signs a browser in: it asks the daemon for a link that works once, for a minute, and
  opens it (`--print` prints it instead; `--sign-out-all` ends every browser session).
  Opening the link sets a session cookie (HttpOnly, SameSite=Strict, for `/v1` only,
  12 hours, kept in the store so a daemon restart does not sign you out), so the
  browser never sees the operator token.
  A browser session has a new `web` role: the front desk's routes, the front desk
  conversation and answering decisions, but not the daemon's setup or minting links.
  Remote use is an SSH tunnel to the daemon's loopback port. See `web/README.md`.
- **A Work section on the project page.** Each repo may keep `docs/WORK.md`: a `## Work`
  heading and one table with the columns `ID | Area | Item | Status | Lane | PR | Notes`.
  The daemon reads it from the repo's base branch as of the last fetch (`origin/<base>`,
  not the working tree), caches it by blob hash, and serves it at
  `GET /v1/projects/{name}/work` (and `GET /v1/unassigned/work`). The web UI groups the
  rows by status, links each to its lane and PR or MR, and flags drift: an open lane no
  row names, a `doing` row whose lane is closed or unknown, and a repo with no file.
  Rows the parser cannot read are reported as warnings. See `docs/work-matrix.md`.
- **A model policy** in `config.yaml` (per-agent catalogue with use-for notes, default
  model and effort, project and repo deny and allow rules, shown by `shepherd models` and
  the `models_list` tool) and a per-run effort for `lane run`, `run continue`, `lane_run`
  and `run_continue`; the front desk chooses model and effort from the permitted list.
- **An install script** (`bin/install.sh`), `docs/INSTALL.md` with per-OS steps, and a
  release workflow that pins Node 22 and refuses to publish without the embedded web UI
  or any of the six archives.

### Interface changes

- New endpoints for projects (`GET /v1/projects`, `GET /v1/projects/{name}`, `GET
  /v1/unassigned`, a brief's draft and approve routes), config (`GET`/`PUT /v1/config`
  and `POST /v1/config/preview`), history (`GET /v1/history/lanes` and
  `/v1/history/runs`), `GET /v1/lanes/{id}/conversation`, `GET /v1/usage`, a run's
  diagnoses and fix (`/v1/runs/{id}/diagnoses`, `/v1/runs/{id}/fix`) and dismissal
  (`/v1/runs/{id}/dismiss`, `/undismiss`), and `GET /v1/feed/stream`.
  `GET /v1/status?detail=1` adds a `detail` object; lane views gain last activity and
  forge MR and pipeline times; the feed has new kinds (`desk_rotated`, run diagnoses).
- New commands: `shepherd standards`, `shepherd stats`, `shepherd host`, `shepherd
  models`, `run dismiss` and `run undismiss`, and the global `--host`, `--workspace`
  and `--repo`; `shepherd web` gains `--allow-settings`. New MCP tools: `usage_stats`,
  `models_list`, `run_dismiss`, `run_undismiss`.
- New config keys: `projects`, `standards`, `standards_docs`, `standards_pack_dir`,
  `standards_when`, `desk.rotate_tokens`, `desk.rotate_cost`, `desk.summary_model`,
  `desk.summary_chars`, `desk.summary_turns`, `desk.tool_output_chars`, `desk.wake`,
  `chat.hyperlinks`, and the `opencode` block (`bin`, `endpoint`, `idle_timeout`,
  `context`, `output`, `request_timeout`, `chunk_timeout`), with the model policy
  keys. Absent keys keep their defaults. The daemon refuses to start on git older than
  2.31.
- New endpoints `GET /v1/projects/{name}/work` and `GET /v1/unassigned/work`, and the
  client call `ProjectWork`.
- New optional config keys `opencode.request_timeout` and `opencode.chunk_timeout`.
  Absent keys use 60 minutes and 10 minutes, raising the previous hard-coded 15 minute
  request limit and 2 minute chunk limit.
- The HTTP API answers 403 to a scoped token calling an endpoint its role does not
  allow. The operator token is unchanged and may call every endpoint.
- `shepherd worker` commands and `shepherd mcp`, when started with `SHEPHERD_TOKEN`
  set, call the daemon at `SHEPHERD_URL` with that token and no longer read
  `daemon.json`. A worker command with no run token refuses instead of finding its run
  from the lane.
- New endpoints: `POST /v1/web/signin` (operator: a one-time sign-in link),
  `GET /v1/web/signin?code=` (the link: sets the session cookie and redirects to `/`),
  `GET /v1/web/session` (the caller's role, and a browser session's CSRF token and
  expiry), `POST /v1/web/signout` and `DELETE /v1/web/sessions` (operator). Paths
  outside `/v1` now serve the web UI. New command: `shepherd web`.
- An unknown path under `/v1` is answered with the API's JSON error (404), not Go's
  plain text; a request to a known path with the wrong method is now that 404 too,
  where it was a 405.
- Every request must name a loopback host (`localhost`, `127.0.0.0/8`, `::1`, any port)
  in its `Host` header; anything else is answered 421, against DNS rebinding. A request
  with a token that carries an `Origin` other than the daemon's own is answered 403.
- A request with the session cookie and no token must come from the daemon's own
  origin (`Origin` and `Sec-Fetch-Site` are checked) and, if it changes anything, carry
  `Origin` and the session's CSRF token in `X-Shepherd-CSRF`. The daemon sends no CORS
  headers.
- The front desk endpoints (`/v1/desk/*`) accept a browser session as well as the
  operator token.
- A request with no token and no session is answered 401 with "not signed in: run
  shepherd web for a sign-in link".

### Fixed

- **A rebased lane's push is judged on its own changes.** Scope was checked against the
  remote's old tip, so after a rebase and force push the base's own files were reported
  as outside the lane's scope; it is now checked from the merge base with the base
  branch.
- **A daemon start from inside an agent run is refused** (`--force-from-run` overrides),
  and per-run and push-block variables are scrubbed from the environment the daemon
  starts with, so a daemon started by an agent no longer carries that run's settings.
- **`daemon restart` and `install` check the config first,** so a broken file replaces
  nothing; a retired key loads with a warning instead of failing.
- **Chat records each turn's own cost,** not the session's running total.
- **The web UI shows a lost daemon connection and reconnects by itself.**
- **OpenCode no longer redirects a hosted provider to the local endpoint.** With
  `opencode.endpoint` set, a model such as `openrouter/qwen/qwen3-coder` used to make
  Shepherd define an `openrouter` provider at the local host. Now only a bare model name
  or `local/<model>` runs on the endpoint; any other `provider/model` is passed to
  OpenCode as written and uses its own provider and login. A prefix other than `local/`
  no longer names a local provider. The run's closing log line reports a priced
  provider's cost instead of always saying no cost. See `docs/opencode.md`.
- `shepherd daemon reload` no longer shuts the daemon down: the daemon treats SIGHUP only
  as a config reload, so a reload no longer interrupts runs or triggers a service restart.
- Agents no longer inherit `SHEPHERD_CLIENT` from the daemon. A daemon started from
  the front desk's tools passed `desk` on to every agent, so lanes an agent opened were
  recorded as opened by the desk.

### Known limits

- **GitLab is the only forge for lanes.** Merge request polling, merge closure, pipeline
  handoffs and merge arming use GitLab through `glab`. GitHub is the release mirror and
  publishing home; GitHub mirror and publication proofs are not built.
- **macOS and Linux are tested; Windows is untested and experimental.** It builds in CI
  and its archives are published, but it has no service-manager integration and does
  not support SIGHUP reload.
- **Not built yet:** workspace-wide leases (scopes are per repository), typed and
  cross-repo work orders, triage and `verified-on:<env>` proofs.
- **A beta.** Public interfaces may change between releases, and there has been no
  independent security review. See
  https://github.com/ubixsys/ubixshepherd/blob/main/docs/VERSIONING.md.
- **Scoped tokens are not isolation.** They stop accidents and tool misuse, but an
  agent running as the same OS user as the daemon can read `daemon.json` and obtain
  the operator token. Real isolation needs agents under a separate account or an OS
  sandbox, planned for later.
- **Web sign-in on a shared machine.** Opening the sign-in link passes it to the
  browser opener on its command line, where another local user could read it for that
  moment and race the browser to use it; `shepherd web --print` avoids that. Anyone
  with the operator token can mint a link. The daemon speaks plain HTTP on loopback, so
  the session cookie is not marked Secure; TLS for direct remote access is later work.

## [0.1.0-beta.1] - 2026-10-09

The first public beta of uBixShepherd: one local daemon coordinates agent work across a
workspace of Git repositories. Work happens in scoped lanes, agents run in those
worktrees, and the front desk brings decisions and activity into one terminal
conversation. This is a beta: public interfaces may change between releases. See
https://github.com/ubixsys/ubixshepherd/blob/main/docs/VERSIONING.md.

### Added

- **One binary and daemon.** `shepherd` provides the daemon, CLI, HTTP API and MCP
  server. It builds for Linux, macOS and Windows on amd64 and arm64. Commands start the
  daemon when needed. `shepherd daemon install` registers a login service with launchd
  on macOS or systemd on Linux. The daemon listens on loopback, stores state in SQLite
  under `~/.shepherd` or `$SHEPHERD_HOME`, and stops agents left behind after a crash.
  On systems with SIGHUP, `shepherd daemon reload` reloads configuration. The daemon
  writes and rotates its own log.
- **Workspaces and repo profiles.** `shepherd init` registers a directory of
  repositories and lets you choose which it manages. Profiles in
  `~/.shepherd/config.yaml` set the base branch, branch model, gate, shared paths,
  worktree setup, agent permission mode, and push, merge and tag autonomy. Defaults
  keep merge, tag and deploy decisions with the person.
- **Lanes and per-repo scope leases.** `shepherd lane open` creates a branch from a
  fresh fetch of the base branch, a worktree and a declared scope. Overlapping scopes
  in the same repository are refused, naming the lane and paths in conflict. Lane
  records retain who opened them and through which surface. `lane close`, `lane scope`,
  `lane review`, `fold gc` and `fold retire` support lane cleanup and review without
  removing unfinished work.
- **Pre-push and release-tag checks.** When it can safely install its hook,
  `lane open` adds the pre-push check; `shepherd hook` can install, remove or report on
  it, and does not replace another hook. For lane pushes the hook checks the branch,
  scope and configured commit-message rules. With `tags: reserved`, it also checks that
  pushed release tags were reserved and include the lane's merge.
- **Lane import and origin records.** `shepherd fold import` can turn a coordination
  file's lane table and matching worktrees into Shepherd lanes, reporting what it
  cannot import. Lane records capture their origin, such as the CLI, MCP, front desk,
  import or a followed release. With `coord_file` configured, Shepherd maintains a
  generated lane and tag-reservation view in that file.
- **Tag reservations.** `shepherd tag reserve` allocates release versions against
  remote tags and live reservations. With `tags: reserved`, the hook refuses an
  unreserved release tag and checks that a lane's tag contains its merge.
- **Agent runs.** `shepherd lane run` starts Claude Code, GitHub Copilot CLI or Cursor's
  `cursor-agent` headless in a lane, under daemon supervision. Prompts are sent on
  standard input, not exposed in process command lines. Each lane keeps its agent
  session for later runs; `run continue`, `run attach`, `run logs`, `run stop` and
  `run show` manage runs. Agent output is redacted before it is stored or shown, and
  `daemon.max_runs` limits concurrent runs per machine.
- **Permission modes and repo autonomy.** Agents use their repo's
  `agent.permission_mode`, defaulting to `auto`. Claude Code supports `auto`,
  `acceptEdits`, `default` and `bypassPermissions`; Copilot maps `auto` and
  `bypassPermissions` to allowing all tools and uses an allow list for the other modes.
  Cursor has no comparable permission modes and runs with `--force`. By default
  agents cannot push. `autonomy.push: agent` allows an agent to push its own lane to
  the repository's `origin`; `autonomy.merge: agent` lets it arm its own GitLab merge
  request to merge when the pipeline succeeds. With `autonomy.push: shepherd`,
  Shepherd checks scope and commit rules, runs the repo's gate itself, then pushes and
  opens or updates the merge request. `shepherd lane ship` does that for committed
  lane work on request. Shepherd never merges.
- **Decisions and requests.** Worker tools let agents use `ask_human` to hold a
  decision with options and a recommendation, `ask_shepherd` to ask a question, hand
  off work or request a review from another lane, and `report` to record progress,
  done or blocked. Answers and replies continue the asking agent's conversation.
  Deterministic rules route requests between lanes or explain why they cannot; reviews
  use a different provider in a fresh session. `shepherd decision` and
  `shepherd request` list and act on them.
- **Cost and quota tracking.** Each run records its attributable cost: dollars for
  Claude Code, Copilot credits converted at a configurable rate, and no reported cost
  for Cursor. `daemon.budget` holds runs Shepherd starts on its own after daily spend
  reaches the limit. An agent that reports a quota limit is held until its reset time,
  or retried after a pause when no reset time is available.
- **GitLab lane watching.** The daemon polls open lanes' merge requests through the
  local `glab` login and stores no forge credentials. A merge closes a lane using the
  forge's merge commit as proof, including squash merges. Failed pipeline job logs are
  sent back to the lane's agent to fix, at most twice per merge request. When a forge
  host is unreachable, the watcher backs off from one to fifteen minutes and resets
  the wait when the host responds.
- **Following dependency releases.** A repo profile's `follows` entry can open a lane
  and start an agent when a dependency publishes a release. It can wait for the
  release pipeline to pass, or follow tags directly.
- **Adopted conversations.** `shepherd session` imports Claude Code sessions run by
  hand in a managed repo, so they can be reopened or asked questions. Their answers
  are read-only, and a lane can route questions to an adopted conversation.
- **MCP tools.** `shepherd mcp` serves operator tools over stdio for Claude Code or
  another MCP client. Tools map to Shepherd CLI commands. Worker tools are for agents
  Shepherd starts.
- **The terminal front desk.** `shepherd chat` runs a Claude Code front desk with
  operator tools and read access to files, but no edit or shell tools. The conversation
  prints inline to terminal scrollback and replays recent history at startup. Ctrl-O
  opens the full searchable transcript in a pager, with markdown rendering in the
  thread. An attention-sorted dock shows lane and run state, merge-request badges and
  counts, and decisions can be answered in place.

### Interface changes

- Added `shepherd request close <id> [--why TEXT]` and the `request_close` MCP tool,
  also available to the front desk. They close a stale request without a reply and
  retain the reason. Requests already replied to, failed or closed are refused.
- Added `/model` in chat to show, set or reset the desk's model. The
  `shepherd chat --model` flag overrides it for that chat, `desk.model` configures the
  front desk, and per-repo `agent.model` selects a model per agent when a run does not
  specify one.
- Added `daemon.log_level` to select `debug`, `info`, `warn` or `error`; a configuration
  reload applies it immediately.

### Changed

- A `go install` build reports the module version recorded by Go instead of `dev`.
- `autonomy.push: agent` now permits a running agent to push only its own lane branch
  to the repo's `origin`; the hook checks the target remote as well as the branch,
  scope and configured commit rules.

### Known limits

- **GitLab is the only forge for lanes.** Merge request polling, merge closure,
  pipeline handoffs and merge arming use GitLab through `glab`. GitHub is the release
  mirror and publishing home; GitHub mirror and publication proofs are not built.
- **macOS and Linux are tested; Windows builds in CI but is untested.** Windows has
  no service-manager integration, and does not support SIGHUP reload.
- **Not built yet:** workspace-wide leases (scopes are per repository), typed and
  cross-repo work orders, triage, the OpenCode adapter, `verified-on:<env>` proofs,
  and the proposed merge-discipline checks.
- **The web UI is a preview.** Its sources are in `web/`; it runs from a development
  server against a running daemon, which does not serve it.
- **`autonomy.push: agent` uses a cooperative pre-push guard, not a security boundary.**
  An agent can bypass it with `git push --no-verify` or by editing the hook. Forge
  branch protection and merge rules remain the enforcement boundary.
- **No independent security review.** See
  https://github.com/ubixsys/ubixshepherd/blob/main/docs/VERSIONING.md#what-the-version-does-not-communicate.
