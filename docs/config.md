# Configuration

`~/.shepherd/config.yaml` is written on the daemon's first start with every setting
commented out; the comments are the reference for each field, and the template is
`internal/config/template.yaml`. A repo's profile (under `repos:`) inherits every field it
leaves out from `defaults:`. This page documents the fields that need more than a comment.

Repo profiles, groups, models, keep-going, the desk and the daily budget can also be kept
in the store per tenant, over this file key by key: see
[tenant-settings.md](tenant-settings.md).

## Standards

See [standards-packs.md](standards-packs.md) for what the fields do.

| Field | Default | Meaning |
|---|---|---|
| `standards` | none | Names of Shepherd packs (folders under `~/.shepherd/standards/`) whose rules the repo's agents are told. A repo's list replaces the defaults', and `[]` clears it. |
| `standards_docs` | `docs/standards`, `docs/architecture`, `AGENTS.md`, `CLAUDE.md` | Paths in the repo holding its own standards. Those that exist are named in the brief and win over a pack rule. Relative, inside the repo. |
| `standards_pack_dir` | `.shepherd/standards` | The repo's own pack directory. A rule with a Shepherd rule's id replaces it; `disabled: true` switches it off. |
| `standards_when` | none | Extra `when` tags active in every lane of the repo. |
| `autonomy.merge` | `human` | Who merges a lane's request: `human`, `after_approval` (Shepherd merges once a person approves, see [merging.md](merging.md)) or `agent` (an agent may arm merge-when-pipeline-succeeds). |
| `autonomy.merge_bots` | none | Usernames whose approval never counts under `after_approval`, besides accounts the forge marks as bots. |
| `autonomy.plan_first` | `true` | The brief tells the agent to post its plan as a decision and wait before changing code. |

## Keep-going

See [keep-going.md](keep-going.md) for the mode. The `keep_going:` section holds its
limits; a field left out or `0` takes its default, and a reload (`shepherd daemon reload`
or a SIGHUP) applies a change to the next check.

| Field | Default | Meaning |
|---|---|---|
| `cap` | `5` | Dollars the mode may spend after it is turned on. At the cap it turns itself off. |
| `max_runs` | `2` | Runs that may be running in the workspace while it is on. A start past it is refused. |
| `idle_hours` | `4` | Hours with nothing started or answered before it turns itself off. |
| `day_end` | `00:00` | Local time of day it turns itself off, `HH:MM`. `00:00` and `24:00` are midnight. |
| `lane_starts` | `3` | Autonomous starts a lane may have in a day before it is handed back to the person. |

`shepherd keep-going on --cap USD --runs N --idle HOURS` overrides the first three for
one session. The daily budget is `daemon.budget`: crossing it turns the mode off when the
budget's cap is hard.

## Follow-through owner

By default Shepherd follows a merge request through: a failed pipeline and unresolved review
threads go back to the lane's agent, up to `watch.fix_tries`. A repo can instead name an
external owner, another service that fixes failures and answers threads. Shepherd then stands
back, and takes an item over if the owner does not act. Set it under `defaults:` or a repo's
`watch:`; a repo's fields override the defaults' one by one.

```yaml
repos:
  app:
    watch:
      follow_through:
        owner: external
        name: reviewbot
        patience: 30m
        author: [review-bot]
```

| Field | Default | Meaning |
|---|---|---|
| `owner` | `shepherd` | `shepherd` or `external`. |
| `name` | `external` | One word used for the owner in the thread. |
| `patience` | `30m` | How long the owner may be silent on an item before Shepherd takes it over. At least a minute. |
| `author` | none | Forge usernames whose review threads are the owner's. Required with `owner: external`, and allowed only then. |

With an external owner:

- A failed pipeline is reported but not handed to the agent. If the head pipeline is still
  failed after `patience`, Shepherd hands it to the agent as it would have. A new pipeline
  restarts the wait.
- A review thread opened by an `author` is left to the owner. Threads by anyone else go
  to the agent as usual. A reply by anyone restarts that thread's wait, and a resolved
  thread drops out. After `patience` with no reply, or at once when the owner's own note
  on it begins `Unfixed:`, Shepherd takes the thread over.
- Taking over is per item and final for it. Takeovers spend the same `fix_tries` budget.
- The AI review job retry, merge detection and the rule that Shepherd never approves or
  merges are unchanged.

## Update

The release check (see [update-check.md](update-check.md)): the daemon asks GitHub about
once a day whether a newer release exists and shows a notice you can dismiss. The notice
carries an Upgrade action; `update.auto` lets the daemon take it by itself. The settings are in the `update:` section, and a reload
(`shepherd daemon reload` or a SIGHUP) applies a change.

| Field | Default | Meaning |
|---|---|---|
| `update.check` | `true` | Turns the check on or off. `false` stops the daemon from calling GitHub. |
| `update.channel` | `beta` | `beta` counts every release, pre-releases included; `stable` only full releases. |
| `update.auto` | `false` | Opt in: install a newer release by itself and restart onto it once no agent is running. Needs `update.check`; it only replaces a release binary it may write, and never retries a release that failed. |

`SHEPHERD_NO_UPDATE_CHECK=1` in the daemon's environment turns the check off regardless of
the config.

## Per-repo run limit

`max_runs` under `defaults:` or a repo's entry in `repos:` caps how many agents may be
running in that repo at once. `daemon.max_runs` stays the cap for the whole machine, so
a repo's limit only keeps one busy repo from taking every slot; it cannot raise the
machine's. Unset or `0` means only the machine's limit applies; a negative number is an
error.

```yaml
repos:
  ubixos:
    max_runs: 2
```

A start past the limit (`lane run`, `run continue`, a routed request or a keep-going
start) is held, not queued: it is refused with a message naming the repo, and a run
Shepherd starts on its own is tried again when a slot frees, exactly as for
`daemon.max_runs`. A reload applies a change.

## Per-model run limit

`daemon.model_limits` maps a model id to how many runs may be going on that model at
once, for a model that serves one request at a time, such as a local one. Each count is
a whole number of at least 1, and each name is a model id with no surrounding spaces;
anything else is an error. A model left out has no limit.

```yaml
daemon:
  model_limits:
    llamacpp/qwen: 1
```

The id is matched against the model a run resolves to (the one asked for, the repo's
`agent.model`, or the agent's default from `models:`). A start past the limit is queued,
not refused: it says "queued: model X is at its limit of N", is kept with the lane's
other queued follow-ups so it survives a daemon restart, and starts when a run on that
model ends, oldest first. A run Shepherd starts on its own is held and tried again when
a slot frees. Other models are unaffected. A reload applies a change.

## Extra OpenCode commands (`agent.opencode.allow`)

`agent.opencode.allow` is a list of bash command patterns added to the allow rules of an
OpenCode run in the repo, for a tool the built-in set leaves out (a linter, a code
generator, another package manager). Set it in `defaults:` or under a repo; a repo's list
adds to the defaults' and a pattern listed twice counts once. Patterns use OpenCode's
wildcards, and `*` matches any text.

```yaml
repos:
  app:
    agent:
      opencode:
        allow: ["make lint*", "go generate ./..."]
```

A pattern must begin with a literal command word, so `*` and `* lint` are errors, and it
may not hold a line break. A pattern that allows `git push` (or a prefix of it, such as
`git *`) or a `glab mr` approve, merge, note or resolve is an error too: pushing is
`autonomy.push`, merging is `autonomy.merge`, and a run never approves or resolves. The
patterns go after the built-in allows and before the built-in denies, so a deny, the
`glab api` write denies and the push rule included, still wins. Other agents ignore the
list. See [opencode.md](opencode.md).

## Groups and the `repos:` section

A group's `repos:` lists repo names; each name need not also appear under the top-level
`repos:`. A repo with no entry there simply uses the `defaults:` profile, so grouping
repos needs no `name: {}` line per repo. Add a `repos:` entry only to override something
for that repo. The same holds for the repo a cache's `made_by` names. A repo is still in
at most one group, and a repeated name is an error.

Parsing cannot know which names are real repos of your workspace, so a name that matches
no repo is not rejected: it simply never matches anything.

A group need not match a group on your forge. Groups were called projects: a file that
still says `projects:` loads with a warning naming `groups:`, for one release, and a file
that sets both is refused. See [groups.md](groups.md).

## Web

The `web:` section holds settings for the browser UI.

| Field | Default | Meaning |
|---|---|---|
| `editor_url` | `vscode://file/{path}` | A URL template for "open in editor" links on the lane page. `{path}` is the file's absolute path (URL-escaped), `{line}` is optional. `{path}` must be present; only `{line}` may be omitted. Empty value hides the links. The scheme must open an application (e.g. `vscode`, `cursor`), not `javascript`, `data`, `vbscript`, `file`, `blob`, or `about`. Validated when the config loads. |

Examples: `vscode://file/{path}:{line}`, `cursor://file/{path}`, `{path}:{line}`.

## Review bots

`review_bots:` names the review bots whose merge request work the web UI's Review bots page
counts: each has a `name`, the bot's forge `user`, the `label_prefix` of its status labels,
the `projects` (repo names) to read and an optional `window_days` (30). It changes nothing
about how a lane runs. See [review-bots.md](review-bots.md).

## Hosted mode (`daemon.public`)

Off by default: the daemon listens on loopback only. Setting `daemon.public` adds a second
listener beyond loopback, with TLS and a login. See [hosted.md](hosted.md) for what it does.

```yaml
daemon:
  public:
    listen: 0.0.0.0:8443
    url: https://shepherd.example.com
    tls: {cert: /etc/shepherd/tls.crt, key: /etc/shepherd/tls.key}   # or trusted_proxies
    trusted_proxies: [10.0.0.5]
    totp_key_file: /run/secrets/shepherd-totp-key
```

| Key | Meaning |
|---|---|
| `listen` | `host:port` of the public listener, with a fixed port that is not `daemon.listen`'s |
| `url` | The public address: `https://` with no path other than `/`, no query or fragment. A trailing slash is dropped |
| `tls.cert`, `tls.key` | PEM files for the daemon's own HTTPS. Both or neither; not with `trusted_proxies` |
| `trusted_proxies` | IPs or CIDRs of a TLS-terminating proxy; the daemon accepts plain HTTP only from them |
| `totp_key_file` | Absolute path to a 0600 file that encrypts the TOTP secret; without it the key is `totp.key` in the Shepherd home, with a warning |

One of `tls` and `trusted_proxies` is required. `daemon.listen` must still be a loopback address.

## Cluster (`cluster`)

Off by default, and opt-in: with no `cluster:` section a daemon is on its own and never dials
anywhere. See [cluster.md](cluster.md) for what it does.

```yaml
cluster:
  role: controller                          # on the controller, which needs daemon.public
  # controller: https://shepherd.example.com   # on a worker, optional
  # primary_worker: macbook-pro             # on a controller: read repos' files from it first
```

| Key | Meaning |
|---|---|
| `role` | `controller` on the daemon workers link to, or empty. It needs `daemon.public` |
| `controller` | On a worker, the `https://` address of its controller. Optional: `shepherd cluster join` keeps the credential, which names the controller, in the Shepherd home. Not with `role: controller` |
| `primary_worker` | On a controller, the worker a repo's files are read from first when it is online with the repo; `repos.<name>.primary_worker` overrides it for one repo (not under `defaults`). A worker's name: lower-case letters, digits and hyphens. A tenant sets it in its own settings. See [repo-files.md](repo-files.md#which-worker) |

The old names are still read for one release, each with a warning that names its
replacement: `role: hub` as `role: controller`, and `cluster.hub` as `cluster.controller`.
Setting `cluster.hub` and `cluster.controller` to different addresses is an error.

## Unknown and retired keys

The file is read strictly: a key Shepherd does not know is an error, so a typo cannot
silently fall back to a default. The one exception is a key Shepherd itself retired or
renamed. Such a key is listed in `config.RetiredKeys` (dotted path to a note, `*` matching
any key at that level, e.g. `repos.*.old_key`); a file that still has it loads with the key
ignored and one warning per occurrence, naming the key and what replaces it. The daemon
logs the warnings when it starts, and `shepherd daemon restart`, `daemon reload` and
`daemon check` print them. Edit the key out of the file to silence the warning. The list
is empty until a key is first retired. A renamed key that is still read, such as
`cluster.hub`, warns the same way without being ignored.

## Auto-widen

By default every widening of a lane's scope is the person's call. A repo can let Shepherd
widen by rule instead, for a small request that stays near the lane's work. No model
decides. Set these under `defaults:` or under a repo in `repos:`.

`widen` is the switch, and it is off until a repo sets it to `auto`. The daemon reads it
when it starts, so turning it on needs a restart.

| Field | Default | Meaning |
|---|---|---|
| `widen` | `human` | `auto` turns the rule on; `human` leaves every widening to the person. |
| `widen_max_files` | 3 | The most files one auto-widen may add. |
| `widen_cap` | 3 | The most auto-widens one lane may have; after that the person is asked. |
| `widen_protected` | none | Globs added to the built-in protected list. A repo's list extends the defaults' list. |

An auto-widen happens only when the request names exact files (no globs) in the same
repo, no other open lane's scope overlaps them, each is in the directory of a file the
lane changed or is a test of one, and none is protected. The built-in protected list
covers CI definitions (`.gitlab-ci.yml`, `ci/`, `.github/`), migrations, `go.mod`,
`go.sum`, `package.json`, other manifests and lockfiles, deploy and secret files
(`deploy/`, `secrets/`, `.env*`, keys), the files that define a lane's own checks
(`Makefile`, `bin/`, `scripts/`, hooks, lint and test configuration) and `docs/WORK.md`. If any condition fails, the
request goes to the person as before.

It acts in two places: when a run ends with files outside its scope, and when an agent asks
a decision that explicitly asks to widen the scope and names the files in backticks, with no
options or alternative such as a revert. In the first the run is continued and told its scope
now includes the files. In the second the decision is answered with a note that says
Shepherd's rule answered it, not the person; the question stays on record. If continuing the
run fails, the widening is undone and the request goes to the person.

Each auto-widen is a feed item naming the files and the checks that passed, and the
merge request description lists the lane's auto-widens.

```yaml
repos:
  myrepo:
    widen: auto
    widen_max_files: 2
    widen_protected: ["internal/billing/**"]
```

## Escalating a follow-up to Claude

When a follow-up round on a merge request (review threads or a failed pipeline) ran on a
cheaper agent or model and left the same items open, the next round runs on Claude Code. See
[follow-through.md](follow-through.md). It is on by default; turn it off under `defaults:` or a
repo's `watch:`.

```yaml
repos:
  app:
    watch:
      escalate: false
```

| Field | Default | Meaning |
|---|---|---|
| `escalate` | `true` | Hand the next round to Claude when the round before it, on another agent or a Claude model other than the repo's default, did not close. |
