# Web groups

The **Groups** tab of the web UI (`shepherd web`) shows groups, which until now existed
only in `config.yaml` and the store (see [groups.md](groups.md)), and the **Board**
can group its lanes by group. The views are read-only: a group is changed in
[Settings, Group config](web-settings.md#groups) (the **Edit** link on a group's page and
the **New group** button on the Groups page lead there) or the configuration file, and its brief
is approved by the person through the front desk.

## Groups view

- **List** (`#/groups`): a card per group with its repos, open lanes, running lanes,
  what waits on the person, and spend against its budget. Repos that are in no group
  are one more card, **Ungrouped**, shown only when it holds a repo.
- **Group page** (`#/groups/<name>`, and `#/unassigned`):
  - its repos, with spend today and against the budget's period (a bar, the words, and a
    note at 80% and at the cap; a group with no cap shows the spend only);
  - what waits on the person: open decisions of its lanes and requests of its lanes, or
    addressed to the group, that are not over;
  - open lanes with their merge request and pipeline badge, as on the Board;
  - recent runs (the last 20);
  - the brief: the approved text with its age and a note when it is past
    `brief_max_age`, and any open draft marked as not approved. Only the approved text is
    ever given to agents. Ungrouped has no brief and no budget.

Spend is the same figure the dispatcher holds runs against (`dispatch.BudgetLines`), with
today's dollars beside it when the period is a month. Token and context detail stays on
the [Usage](usage-stats.md) page: the usage stats are not cut by group, and the store
knows no groups, so the page links there rather than repeating it.

On a controller, the list ends with **Repos on workers**: each worker's repos by origin,
with the worker's chip. Selecting one opens a lane in it, on the worker the controller
routes the repo to ([cluster.md](cluster.md#in-the-web-ui)).

### Groups on a controller

A controller holds no checkouts: the repos of its groups are on its workers. A group
member matches a worker's repo by normalised origin (host and path, lowercase, without
`.git`, a user or a port, so `git@gitlab.example.com:group/app.git` and
`https://GitLab.example.com/group/app` are one repo), in this order:

| The member is | It matches |
|---|---|
| The name of a repo of the controller's own that has an origin remote | That remote alone |
| Written as a remote: `gitlab.example.com/group/app`, or its SSH or HTTPS URL | That origin |
| Any other name | Each worker repo the worker calls by that name, and every repo with the same origin on another worker |

An origin is in at most one group, the first by name that matches it. On the Groups
list each group's row shows its repos on workers with each worker's chip, and its open
lanes count the workers' too. A group's page adds **On workers**: those repos, and the
workers' open lanes, each with its worker, opening by the worker's own id. A worker's repos
are known while it is online; its open lanes are the ones the controller stores, so they
stay while it is offline. Only the workers of the caller's tenant count. Ungrouped holds
the worker repos and lanes no group matches.

## Board by group

The Board's rows are unchanged; they sit under a header per group with a summary
(`3 open · 1 running · 1 waiting · $1.20 today`), collapsible, groups by name and
Ungrouped last. A group with nothing needing attention still shows its header, since
an empty group is information.

- **Open** is the daemon's count of open lanes, including idle ones the Board has no row
  for. **Running** and **waiting** are counted from the rows beneath, so a summary never
  disagrees with them. **Spend** is today's dollars from the daemon.
- **View: By group / Flat** is remembered in the browser (`localStorage`, key
  `shepherd.board.view`), as are the collapsed groups. With no group configured the
  toggle is not shown and the Board is flat as before.
- Keyboard navigation (`j`/`k`) skips rows of collapsed groups.
- On a controller, a worker's open lane sits under its group, in an **On workers** list
  with its worker's chip, and counts in the group's open lanes. **On workers, in no
  group** below the groups lists the rest (all of them in the flat view, as **On
  workers**). They open by the worker's own id ([cluster.md](cluster.md#in-the-web-ui)).
- Closed lanes stay in the flat **Finished** history below the groups: they carry no
  attention state, and that list is a range filter more than a status.

## API

All read-only, open to browser sessions and the front desk like the other reads, and
refused to agents' worker tokens.

| Route | Answers |
|---|---|
| `GET /v1/groups` | `{groups: [GroupSummary]}`: each configured group by name, then Ungrouped (`unassigned: true`, empty name) when some repo is in none |
| `GET /v1/groups/{name}` | `GroupDetail`: the summary, `open_lanes`, `runs`, `pending_decisions`, `pending_requests` and `brief` (a `BriefView`) |
| `GET /v1/unassigned` | `GroupDetail` for the repos in no group, without a brief or budget |
| `GET /v1/groups/{name}/brief` | unchanged: the brief alone |

Groups were called projects until this release: `/v1/projects`, `/v1/projects/{name}` and
the routes under it answer as the `/v1/groups` ones for one release, with `Deprecation:
true` and a `Link` to the new path, and every body still carries the old names beside the
new ones (`projects` beside `groups`, `project` beside `group`). The web UI's `#/projects`
and `#/projects/<name>` redirect to `#/groups`.

Ungrouped has its own path so that no group name can clash with it. A group's
summary is built from the daemon's own reads (lanes, runs, decisions, requests, spend
rollup and the live configuration); nothing new is stored. On a controller, every summary
also has `worker_repos` (each `worker`, the worker's `name` for the repo and its `origin`)
and `worker_lanes` (each `worker`, `id`, `name`, `origin`, `repo` while the worker is
online, and `online`), from its workers' last repos frames and its stored lanes;
Ungrouped is listed when only a worker's repo or lane is in no group. `lanes` and the
other counts stay the controller's own.

## The chat dock

`shepherd chat`'s dock (`internal/chat`) shows groups without giving up its sort by
urgency or its budget of a third of the screen. See [chat.md](chat.md) for the keys.

- **The counts row is global.** `2 needs you · 1 broken · 3 working` is the glance that
  matters, and per-group counts would not fit a narrow terminal.
- **The group is in the item row.** When more than one group has items, a lane shows
  as `shop/feat-login`, the way the dock already qualifies a lane name two repos share.
  An item of Ungrouped has no prefix. With one group, or none, or a daemon that does
  not list groups, nothing changes.
- **Grouping is on demand and only in the expanded dock.** `/dock` opens the whole dock;
  `p` there, or `/group`, switches it to a header per group with a summary line
  (`shop  3 open · 1 running · 1 waiting · $1.20`). The compact dock stays sorted by
  urgency. The number keys `1` to `9`, or `/group collapse <group>`, fold a group.
  The choice and the folded groups are kept in the daemon's settings (`dock.group` and
  `dock.collapsed`), as the desk's model is.
- **Open lanes and spend come from `GET /v1/groups`; running and waiting come from the
  dock's own rows**, so a summary always agrees with what is listed.
- **Ungrouped is hidden when it has nothing to show**, that is, when it holds only idle
  lanes. A group with no open lanes and no items is hidden too.
- **A group's spend is shown only in the expanded dock.** The compact dock's rows are
  for what needs action.
- **Budget pressure has a row of its own while it lasts**, even when the group's lanes
  are quiet: in the warn tone from 80% of a cap, and in the broken tone, marked
  `runs held`, for a hard cap that is reached.
