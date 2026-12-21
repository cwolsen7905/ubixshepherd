# Web settings

The **Settings** tab of the web UI (`shepherd web`) reads and edits Shepherd's
`config.yaml`: the daemon, the front desk, chat, OpenCode, the defaults, each repo's profile
and each group's budget. It is the same file the CLI and a text editor use. It can also
edit the tenant's own settings in the store (see [This tenant](#this-tenant)).

## The pages

Settings is a set of sub-pages, each with its own address. In the sidebar, **Settings**
opens General and lists the others under it while one is open, in the order below, with the
policy pages under a **Policy** heading. On a short window the list scrolls so the open page
stays in view.

| Page | Address | What it holds |
|---|---|---|
| General | `#/settings/general` | Daily cap, Keep going's cap, parallel lanes, the forge watcher's poll status, the theme, the keys, and the daemon's and chat's fields under **Daemon and chat** |
| Tenant | `#/settings/tenant` | **Editing**: the config file or this tenant's settings, and the keys the tenant's settings set |
| Agents | `#/settings/agents` | Each agent CLI with its model and today's lanes and spend, its sign-in ([Agent sign-ins](#agent-sign-ins)), and the agent defaults (model, permission mode and the rest), the desk and OpenCode |
| Workers | `#/settings/workers` | Enrolment on a controller: add, revoke and remove a worker, and the primary worker repos are read from ([Workers](#workers)) |
| Users | `#/settings/users` | Signed-in devices on a hosted daemon. Users, roles and second factors are managed with `shepherd user`; this page says so, as listing them here is not built yet |
| Policy: Rules | `#/settings/rules` | What each layer (built-in, workspace, group, repo) lets an agent do: push, merge, tag and deploy. Read only |
| Policy: Classifiers | `#/settings/classifiers` | A placeholder: classifiers are not built yet |
| Policy: Guardrails | `#/settings/guardrails` | A placeholder: guardrails are not built yet |
| Policy: Review bots and merging | `#/settings/merging` | Who merges each repo, what each review bot did ([review-bots.md](review-bots.md)), and a link to Rules |
| Repos | `#/settings/repos` | The defaults and each repo's profile, with how many keys each repo sets over the defaults; add a repo |
| Group config | `#/settings/groups` | Each group's fields and repos; add and delete a group ([Groups](#groups)). The Groups view, `#/groups`, shows their work |

Rules, Classifiers, Guardrails and Review bots were top-level views; their old addresses
(`#/rules`, `#/classifiers`, `#/guardrails` and `#/review-bots`) open their pages here.

Every configuration page edits the same draft: a change staged on one page stays while you move to
another, and the bar at the foot shows one diff of all of them, with one Save. The old
address `#/settings` opens General, and `#/settings?scope=<scope>` opens the page that
scope is on (a repo or the defaults on Repos, a group on Group config, the desk or OpenCode on
Agents, the daemon or chat on General).

## What it does

- Shows each repo's profile with its own values and the ones it inherits from the
  defaults. An inherited value is greyed with its source; the **Override** box makes it
  the repo's own, and unticking it removes the key so the default applies again.
- Previews every change as a diff of `config.yaml` before saving, and shows validation
  problems beside the field they name.
- Saves by editing the file in place: comments, key order and sections it was not asked
  about are kept. The previous file is kept as `config.yaml.bak.<time>` beside it (the
  last 10), and the file is replaced atomically.
- Reloads the daemon's config in process after a save, as `shepherd daemon reload`
  does, so it works on every platform. Running agents keep what they started with;
  `daemon.listen` and `daemon.poll` need a restart (the form says so).
- Refuses to save over a file that changed on disk since the page read it, so a hand
  edit is never clobbered. Reload the page's copy and review the change again.

The writer round-trips YAML through a node tree. Indentation is normalised to two
spaces and blank lines between entries may move; values are never reinterpreted. A
file that is only comments (the first-start template) keeps them all and gets new keys
appended.

## This tenant

**Editing**, on the Tenant page, switches between **Config file** (the default) and
**This tenant**; every other page names the one being edited in its header, with a link
back to Tenant. This tenant is the tenant's own settings in the store, which lie over `config.yaml` key
by key ([tenant-settings.md](tenant-settings.md)). The Tenant page lists the keys the
tenant's settings set. The form, the diff and the confirm for
risky lines work the same way against `/v1/tenant-settings`. An unset field shows the value
in force with where it comes from: `from the file`, `inherited` or `default`; setting it
makes it the tenant's, and unsetting it gives the file's value back. The rows that belong
to the machine (parallel lanes and the forge watcher) are left out. A
save of the default tenant's settings applies at once; another tenant's is used where its
work runs. Switching is refused while changes are staged, so nothing is lost.

On **Config file**, a key the tenant's settings set is marked **Tenant overrides**, with the
value in force from them: the file's value for that key is not in force, and a merging row
says so in its description. Change it under **This tenant**, or unset it there to give the
file's value back.

## Agent sign-ins

On **Agents**, a row per agent CLI Shepherd can sign in on the daemon's machine (Claude
Code today) says which sign-in its work uses: yours, the tenant's, or none, with the kind
and how long ago it was set, never the value. **Sign in** (or **Change**) opens the Sign in
panel beside the page; it is not a staged setting and saves on its own confirm. See
[agent-signin.md](agent-signin.md#the-sign-in-panel).

## Workers

On a controller (`cluster.role: controller`), Settings, Workers lists its workers: whether each is
online, its version, tenant, owner and daemon id, with a link to the worker's own page
(`#/workers/<name>`), where its lanes, runs, repos and agents are.
**Add worker** takes a name and an optional owner (empty is you) and shows the enrolment
code once, with the whole `shepherd cluster join <address> <code>` command to run on that
machine and buttons to copy either. The address is `daemon.public.url`. Revoke and Remove
ask first; Remove and Revoke are destructive buttons. On a daemon that is not a controller
the page says so. See [cluster.md](cluster.md).

Under **Reading repos**, **Primary worker** sets `cluster.primary_worker`: the worker a
repo's files are read from first when it is online with the repo. It is staged, diffed and
saved like any other setting, and on This tenant it is the tenant's own. A repo names its
own on Repos (`primary_worker`). See [repo-files.md](repo-files.md#which-worker).

## Groups

Groups live under `groups:` in `config.yaml` (`projects:`, the old key, is still read for
one release, and the first save from Settings renames it). Settings edits them in the
same preview, save and etag flow as everything else; nothing is written until the diff
is reviewed and saved.

- **Add a group.** The *add a group* box on Settings, Group config, under the list of groups, takes a
  name (letters, digits, dots, dashes and underscores) and starts the group with an
  empty `repos` list, so it is written even before it has a repo. Its other fields
  (budget, brief age, caches, intake rules) are the group's page of the form.
  The **New group** button on the Groups page opens Settings, Group config with that box ready.
- **Repos.** A group's repos are a checklist over every configured repo. Each repo says
  which group it is in now. A repo is in at most one group, so ticking one that
  another group holds moves it: the draft changes both groups' `repos` lists, and the
  review shows both as one diff. Unticking leaves the repo in no group, where the
  Board lists it as Ungrouped.
- **Delete a group.** *Delete group…* on its page asks first, naming the repos that
  become Ungrouped and warning that its budget, caches and intake rules go with it.
  Confirming only adds the removal to the draft; the review and save make it real. A rule
  in another group that names the deleted one as `from` fails validation, so the save
  is refused with that message until the rule is changed.
- **Edit** on a group's page (`#/groups/<name>`) opens
  `#/settings/groups?scope=group:<name>`.

A session that cannot save sees none of the add or delete controls, as for repos, but the
repo checklist still previews.

## Who may save

| Caller | Read and preview | Save |
|---|---|---|
| Operator token (the CLI, `curl`) | yes | yes |
| Browser session from a sign-in link (`shepherd web`) | yes | only if its sign-in link asked for it |
| Browser session from a hosted login | an admin or owner of `default` | only an owner of `default` |
| Front desk, agents | no | no |

A browser session is read-only by default. `POST /v1/web/signin` takes an optional body
`{"allow_settings": true}`; the session that link starts may save. The CLI exposes this
as `shepherd web --allow-settings`. The flag lives with the session in daemon memory
and ends with it: after a daemon restart, a session reloaded from the store reads but
cannot save, so sign in again. The UI says so when the session cannot save, and still
lets you review the diff a save would make.

On a hosted daemon a login's session may save only when its user is an owner of the
`default` tenant, and a save is refused to any user whose role is lower, whatever their
session allows: the config holds every repo's permission mode and autonomy, for every
tenant.

The front desk is never given these routes: it could otherwise widen its own autonomy.

### Changes that need confirming

A change that gives agents more power is refused by the server (HTTP 428) until its
path is in the request's `confirm` list, and the UI asks for a typed `confirm`. These
are, by effective value of a repo or the defaults:

- `autonomy.push`, `merge`, `tag` or `deploy` moving toward `shepherd` or `agent`
- `autonomy.plan_first` turned off
- `agent.permission_mode` set to `bypassPermissions`
- `gate` emptied
- an entry removed from `forbid`

A repo that merely inherits a raised default is named once, under `defaults`.

## API

All under `/v1/config`; types in `internal/api/config.go`.

| Request | Answer |
|---|---|
| `GET /v1/config` | `ConfigDoc`: `etag`, the file as written (`raw`), the config it gives (`effective`), `defaults` and `repos` each as `{raw, effective, overridden}`, `groups` (also as `projects` for one release), `can_write`, and `sections` (the form's field description) |
| `POST /v1/config/preview` | `ConfigPreview`: the diff and any `risky` changes; nothing is written |
| `PUT /v1/config` | `ConfigSaved`, or a refusal below |

A change is `{etag, ops, confirm}`. Each op is `{path, value}` to set a key, or
`{path, unset: true}` to remove it; `path` is the keys from the top of the file
(`["repos", "api", "autonomy", "push"]`). The result must pass `config.Parse` (the same
check as at daemon start, unknown keys included) before anything is written.

| Status | Meaning |
|---|---|
| 403 | The caller may not save (a browser session not signed in with `allow_settings`, a hosted user who is not an owner of `default`, or the desk or a worker) |
| 409 | The file changed on disk since `etag` was read |
| 422 | The result is not a valid config; `problems` says why |
| 428 | The change needs confirming; `risky` lists the paths to send back in `confirm` |

## Adding a field

The form is built from `sections` in `GET /v1/config`. Each section's fields come from
the `yaml` tags of the structs in `internal/config` by reflection (`configSections` in
`internal/daemon/configfields.go`), so a field added to `Profile`, `Daemon`, `Desk`,
`Chat`, `OpenCode` or `Group` appears as a plain input of the right kind (string, number,
bool, list, map, or JSON for a structured value) with no change to the web code. To give
it a label, help text, a closed set of choices, a group or a `power` mark, add an entry
to the matching table in `configfields.go`. The standards fields (`standards`,
`standards_docs`, `standards_pack_dir`, `standards_when`) are described this way.

`chat.hyperlinks` (the *Chat* section) is read when `shepherd chat` starts, so a
saved change or a daemon reload does not reach a chat already running: restart the chat
to apply it.

An editor for the standards packs' rule files is not part of this: those are files under
`~/.shepherd/standards/<pack>/`, not keys in `config.yaml`. A later tab can reuse the
same etag, preview and save shape from `internal/configedit` for them.

## What is not here yet

- Restoring a backup from the UI (the files are beside `config.yaml`).
- Creating a group or editing its intake rules and caches field by field: they show
  as JSON.
- A hint from `internal/config` for choices and help (struct tags or an exported table)
  would replace the tables in `configfields.go`.
