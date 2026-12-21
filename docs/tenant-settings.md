# Tenant settings

A tenant's own settings live in the daemon's store, not only in a machine's
`config.yaml`. They are the parts of the file that say how a team works:

| Section | What it holds |
| --- | --- |
| `defaults`, `repos` | Repo profiles: base branch, gate, autonomy, `agent.permission_mode`, models, briefs |
| `groups` | Groups: their repos, brief, budget and intake (`projects`, the old name, is read as `groups` and renamed when the daemon starts) |
| `models` | The model policy by agent |
| `keep_going` | Keep-going's limits |
| `desk` | The front desk's model, wake mode, rotation and budget |
| `daemon.budget`, `daemon.budget_cap` | The daily spend ceiling |
| `cluster.primary_worker` | On a controller, the worker a repo more than one worker holds goes to ([cluster.md](cluster.md#which-worker)); a repo's `primary_worker` overrides it |

Everything else in the file (where the daemon listens, `daemon.public`, the cluster's role and controller, the
web UI, update checks, OpenCode's limits, review bots) is the machine's and stays in the
file. A tenant's settings are refused if they set any of it.

On a daemon you run on your own machine nothing changes until you import: with no
settings in the store, `config.yaml` is the whole story, as before.

## How the store and the file combine

The store overrides the file, key by key:

- A mapping set in both is merged key by key, all the way down. Setting
  `repos.api.agent.model.claude` in the store keeps the file's `repos.api.gate` and its
  `agent.model.copilot`.
- Any other value set in the store (a string, a number, a list) replaces the file's whole.
  A store list of `forbid` patterns is the list; it is not added to the file's.
- A key the store does not set keeps the file's value, and a key neither sets keeps its
  default. Removing a key from the store gives the file's value back.

Only the default tenant has the file under it: it is the tenant a daemon on its own keeps
its repos in. Every other tenant's settings lie over the built-in defaults alone, so a
tenant never inherits another's repo names or briefs from the machine's file.

The default tenant's settings are also what the daemon runs on. A save puts them in force
at once, the same reload a `SIGHUP` does. A reload of the file keeps them over it; if the
file was edited so that they no longer load over it, the reload is refused and the daemon
keeps what it runs on, saying why on the feed. At start, settings that no longer load
leave the daemon on the file alone, and the feed says so.

Once a key is in the store, editing it in the file changes nothing: the store's value wins.
`shepherd settings show` says which values come from where.

## Reading them

```sh
shepherd settings show           # where each value set comes from: tenant or file
shepherd settings show --json    # the whole read: raw, effective, origins, profiles
```

`GET /v1/tenant-settings` answers with the tenant's own document (`raw`), what is in force
for its sections after the file and defaults (`effective`), and `origins`: each value set,
by dotted path (`repos.api.autonomy.push`), with `tenant` or `file`. Each repo profile lists
the paths the tenant overrides. A viewer of the tenant may read them.

## Importing a config.yaml

A team moving onto a hosted daemon, or a person who wants their laptop's settings in the
store, imports a `config.yaml` once:

```sh
shepherd settings import ~/.shepherd/config.yaml --dry-run   # what it would write
shepherd settings import ~/.shepherd/config.yaml             # write it
```

The file is read on the machine running the command and sent to the daemon, which says
what it writes before writing anything:

- one entry per repo profile, group and agent's model policy the file names, each
  replacing the tenant's entry of the same name whole and leaving the others;
- one per other section (`defaults`, `keep_going`, `desk`), replacing it whole;
- `daemon.budget` and `daemon.budget_cap`, and nothing else of `daemon`;
- `cluster.primary_worker`, and nothing else of `cluster`.

The machine's sections are listed as left to the file. The diff of the tenant's document
follows. An import that gives agents more power than the tenant has now (a raised
`autonomy`, `plan_first` off, `bypassPermissions`, a gate removed, a `forbid` pattern
dropped) lists those lines as risky and is written only with `--confirm`. Importing the
same file again writes nothing. The file must load as a config, or nothing is written.

## Changing them

`POST /v1/tenant-settings/preview` and `PUT /v1/tenant-settings` take the same change as
the config editor (`{"etag", "ops": [{"path": [...], "value": ...} | {"path", "unset":
true}], "confirm"}`), applied to the tenant's document. A preview shows the diff and the
risky lines and saves nothing. A save is refused with 409 when the settings changed since
the etag was read, 422 when the result would not load over the file, and 428 until every
risky path is in `confirm`. Previewing, saving and importing are an admin's of the tenant,
or the operator token's; the front desk and agents are refused every one of these routes.

## Runs on a worker

A controller holds no checkouts: its workers run the agents. When the tenant keeps
settings in the controller's store, every action the controller sends a worker carries the
tenant's repo profiles: its defaults, and the profile of each of the worker's repos that the
tenant names. A profile names a repo as a group member does: it matches a worker's repo
by normalised origin, through a controller repo of that name with a remote or a name
written as a remote (`gitlab.example.com/group/app`), and otherwise by the name the worker
gives the repo. The worker runs on them capped by its own config, so a controller can lower
what agents may do on a worker and never raise it.

The worker keeps the profiles it was sent by tenant, in memory and in its store, and runs
every lane on them until an action brings different ones; a restart takes them up again.
An action from a tenant that keeps no settings carries none, and the worker drops that
tenant's profiles and no other's. Profiles that name a tenant other than the one the
worker's link is in are refused with 409. Where profiles of several tenants are held, the
worker is capped by each in turn, and a model or effort only the controller names is left
to the worker. The feed says each time the profiles in force change. Settings that do not
load at the controller refuse the action with 409, so a worker never runs on less than the
person set; a failure of the controller's own is a 500.

The cap takes, for each repo, the controller's profile and the worker's own effective one:

| Setting | What the worker runs on |
| --- | --- |
| `autonomy.push`, `merge`, `tag`, `deploy` | The lower of the two, on the scale `human` < `shepherd` and `after_approval` < `agent` |
| `agent.permission_mode` | The lower of the two, on the scale `default` < `acceptEdits` < `auto` < `bypassPermissions` |
| `autonomy.plan_first` | On when either has it on (unset is on) |
| `autonomy.merge_bots`, `forbid` | Both lists, so neither loses a guard |
| `agents` | Those both allow; an empty list allows all, so the other's applies; none in common allows none |
| `max_runs` | The smaller of the two that are set |
| `agent.model`, `agent.effort` | The controller's choice for an agent it names, the worker's for the rest; a model must still pass the worker's model rules |
| Everything else | The worker's own: its gate and setup commands, branches, worktree root, standards and brief run on its machine |

A value either scale does not know ranks above every value it knows, so an unknown mode
from a newer controller is capped to the worker's.
