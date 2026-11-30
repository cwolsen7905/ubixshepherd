# Tenant settings

A tenant's own settings live in the daemon's store, not only in a machine's
`config.yaml`. They are the parts of the file that say how a team works:

| Section | What it holds |
| --- | --- |
| `defaults`, `repos` | Repo profiles: base branch, gate, autonomy, `agent.permission_mode`, models, briefs |
| `projects` | Projects: their repos, brief, budget and intake |
| `models` | The model policy by agent |
| `keep_going` | Keep-going's limits |
| `desk` | The front desk's model, wake mode, rotation and budget |
| `daemon.budget`, `daemon.budget_cap` | The daily spend ceiling |

Everything else in the file (where the daemon listens, `daemon.public`, the cluster, the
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

- one entry per repo profile, project and agent's model policy the file names, each
  replacing the tenant's entry of the same name whole and leaving the others;
- one per other section (`defaults`, `keep_going`, `desk`), replacing it whole;
- `daemon.budget` and `daemon.budget_cap`, and nothing else of `daemon`.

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
