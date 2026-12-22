# The front desk's session

The daemon's front desk is one Claude Code session per workspace, resumed headless on
every turn: the person's messages, and Shepherd's wake-ups for the swarm's events. Each
turn rereads the whole session, so a long day of use grows slower and dearer turn by turn,
mostly from long tool results (run logs, request lists) that stay in the context for good.
Two things keep it small: the session is **rotated** once it grows past a threshold, and
what each tool returns to the desk is **capped**.

## Rotation

At the end of a turn, Shepherd checks two measures:

| Measure | From | Setting | Default |
|---|---|---|---|
| Context size | The input and cache tokens of the turn's last model call, as Claude Code reports them | `desk.rotate_tokens` | 150000; 0 never rotates on size |
| Session cost | The session's total cost, as Claude Code reports it | `desk.rotate_cost` (dollars) | unset: never rotates on cost |

When either is passed, the daemon ends the session and the feed gets one `desk_rotated`
item saying why. The next turn starts a new session seeded with a summary. Nothing else
changes for the person: the thread, its history and the streams go on as they were, and
the turns already queued, and the swarm's events waiting for the desk, run in the new
session in their order.

A rotation never happens mid-turn: a turn that was interrupted, failed, or cut short by a
new conversation or the daemon stopping is not measured, and the session is checked
again after the next turn.

Starting a new conversation on purpose (`POST /v1/desk/new`, which a client offers as a
new conversation) takes the same path: its first turn is a new session seeded with the
same summary. Only the very first session of a workspace, with no earlier turn to
continue, starts without one.

Claude Code's own prompt, the brief and the tools come to over 20000 tokens before
anything is said, so `desk.rotate_tokens` is at least 50000.

## The summary

The summary is built by Shepherd from its own records when the new session starts, not
written by a model, and every part of it passes through the same redaction as agent
output. It holds, in this order:

1. Decisions waiting for the person, with options and recommendation.
2. Requests between lanes not yet replied to.
3. Runs in flight, with each one's task and its latest report line.
4. Open lanes, with scope, state and how they were opened.
5. Standing rules: the desk's model, `desk.wake`, and for each repo its base branch,
   autonomy (push, merge, tag, deploy, plan first), permission mode, gate and brief.
6. Decisions the person already answered (the newest five).
7. The last finished runs (five), with outcome, commits and cost.
8. Spend today, by source, against the daily budget.
9. Optionally, a notes paragraph: with `desk.summary_model` set, that model is asked once,
   with no tools and no saved session, for a short paragraph on what the person is after
   and what is still open, from the summary itself. Its cost counts as the desk's. If
   it fails or takes too long, the summary goes without it.
10. The last turns of the thread, verbatim: the message that started each and the desk's
    reply (`desk.summary_turns`, default 6), newest first while they fit.

Each item is cut to a line, each list to twelve items, and the whole summary to
`desk.summary_chars` (default 6000): the records first, then the quoted turns in what room
is left. The summary goes to the new session on standard input before the turn's own
message, never on the command line, and is never stored in the thread. The new session's
brief says that it continues an earlier conversation, what the summary is, and not to
re-derive the facts in it.

What the summary never holds: credentials or tokens (the desk's own token is in its
environment, never in its messages, and anything shaped like a credential in the records
is replaced by `[REDACTED]`), agent output beyond a run's latest report line, tool
results, and the old session's transcript.

## What tools return to the desk

The desk's operator tools run `shepherd mcp --scoped --max-output N`, with N from
`desk.tool_output_chars` (default 4000, at least 500). A tool's output longer than that
keeps its start and its end, with a line in between saying how much was cut and how to
read more: for `run_status`, the run's whole log, redacted, is a file the desk can read
in parts with its Read tool.
MCP clients other than the desk get no cap of their own (only the general one that keeps
the start and end of a very long log).

## Reading lean

Everything a tool returns stays in the desk's conversation, and every later turn pays for
it again. So the desk's brief tells it to answer where work stands from what Shepherd
already knows (`group_list` and `group_brief`, a group's approved brief; `next_list`,
`lane_list`, `run_status`) before reading a repo's files; to list before reading
(`repo_files`), search before reading a whole file (`repo_search`, which returns the
matching lines with their paths and line numbers), and read only the lines it needs
(`repo_cat` with `offset` and `limit`, at most 32 KiB at a time). See
[repo-files.md](repo-files.md).

## On a controller

A controller has no checkouts: the person's repos live on its workers
([cluster.md](cluster.md)). The desk's brief there says so, and never to suggest adding
a repo to the controller's workspace. Its tools that read or act on a repo, a lane or a
run (`lane_open`, `lane_run`, `lane_list`, `lane_diff`, `lane_close`, `lane_ship`,
`lane_widen`, `lane_narrow`, `repo_files`, `repo_search`, `repo_cat`, `run_list`, `run_status`, `run_continue`, `run_stop`,
`run_why`, `decision_list`, `decision_answer`, `request_list`, `request_close`) take an
optional `worker`. A call that names a repo (by its origin, or its name on a worker) and
no worker goes where the controller's route says ([cluster.md](cluster.md#which-worker)):
a lane's work to the lane's worker, anything else to the tenant's primary worker for the
repo, else the one that fetched it last. The answer starts with the worker, its name for
the repo and why, and names the other workers that hold the repo, so the desk can say
where it acted and the person can pick another. Ids of runs, decisions and requests are
the worker's, so a call about one names its worker. A tenant's caller is never routed to
another tenant's worker. On a daemon that is no controller the tools run where they are.

A next-up item names a worker's repo by its origin. `lane_open` with its `item` opens the
lane on the worker; the controller keeps the item, checks it as for a local lane, and
links it as `<lane>@<worker>` in the item's lane, so the item shows started on that worker.
An item that only expects a lane name is never taken for one started, since no lane's name
holds an `@`. A tool that acts on a lane the controller has not yet stored is refused
rather than sent to a guessed worker; a read of one looks for it by the repo alone.

## Reading a lane's changes

`lane_diff` reads what a lane holds against its base, and changes nothing: the commits, the
committed changes, the uncommitted changes in the worktree and the untracked files, each
file marked inside or `OUT` of the lane's scope. By default it returns the stat, a few
hundred characters for a small lane. `files` adds each file's hunk headers, and `file` one
file's patch as the lane would ship it, so the desk reads the stat first and then only the
files that matter. It is bounded (30 commits, 200 files, 64 KiB per file) and secrets are
masked before it is cut. Use it to see whether a lane's work is inside its scope or ready
to ship before telling the person, and to answer "what did that agent change". It is read
only: the desk still cannot edit, and a file marked `OUT` is the person's to rescope or
revert, not the desk's.

## What waits on the person

Each `[Shepherd] Since your last turn` message ends with a tagged
`[Waiting on you (N)]` line listing the decisions, held merge requests, lanes to ship and
proposed Next-up items that need the person ([waiting-on-you.md](waiting-on-you.md)). The
desk repeats it at the end of its reply, so the person sees it without digging through
the thread.

## The next-up list

`next_list`, `next_add` and `next_update` are the desk's tools for the list of work that is
planned but not being acted on.

| Tool | What it does | Who decides |
|---|---|---|
| `next_list` | Reads the list in the person's order: approved, then planned, then deferred, each with its plan doc and, once a lane is open for it, the lane and merge request. The item marked next is the first approved one with no lane. `all` adds done and dropped items. A `matrix` list follows: the repos' `docs/WORK.md` rows with status `todo` or `blocked`, read-only and with no id. | Read only |
| `next_add` | Adds an item as `planned` when the person says "put X on the list", and, without being asked, for concrete work the person and desk agreed in chat that is not being started now. The desk calls `next_list` first, quotes the person in the note and says in one line that it added it. | The desk may add; the item shows as proposed until approved |
| `next_update` | Changes an item's title, note, plan, repo or lane hint; with `state` or `move`, approves, defers, drops, finishes or reorders it. | `state` and `move` are the person's |

Approval follows the rule `decision_answer` does. The daemon refuses `state` and `move`
(and `next_add` with `approved`) from the desk outside a turn the person started, so a
`[Shepherd]` event can never be the reason an item moves, and an agent's token reaches none
of it. `started` and `done` are not set: they follow the linked lane, which opens with
`lane_open` and the item's `item` id (or `shepherd lane open --item N`), and the item is done
when that lane's merge request merges. The desk does not add items from its own
ideas: it puts on the list what the person asked for or agreed to in the thread (never
approved, so it is not lost when the session rolls over), and says which items agents or it
proposed. Work it only suggested and the person did not take up is not agreed.

## Scoping a lane from a document

Before opening lanes from a document that names the work (a review, an issue, a plan), the
desk reads the files and lines it cites (`repo_search`, then `repo_cat` with an offset and
limit) and scopes each lane to those files plus their tests, rather than to a file guessed
from a title. It says the scope it chose and where it comes from when it opens the lane.

## Widening a lane's scope

An agent that needs a file outside its lane's scope asks the person in a decision. Once the
person has answered, `lane_widen` adds the globs they approved to the open lane, so the lane
does not have to be closed and reopened. The tool maps onto `shepherd lane widen <lane>
--decision N --add GLOB...`, which calls `POST /v1/lanes/{id}/widen`.

| Check | Refusal |
|---|---|
| The desk's token is for a turn the person started (the rule `decision_answer` and `next_update` follow) | 403: the desk may not widen a scope in a turn Shepherd started; an agent's token never reaches the route |
| `decision` is an answered decision raised by a run of this lane | 409: it is open, or belongs to another lane |
| No other open lane's scope overlaps the globs (the Fold's lease rule, as for `lane_open`) | The reason names the lane that holds them; nothing changes. When that lane may be finished (its merge request is recorded as merged, or a commit made on its branch is in its base as last fetched and so is its tip), the reason says so and names it to close after a check. A branch never committed to, or only fast-forwarded to its base, is not called finished; closing still refuses a lane with a running agent, uncommitted changes or an unmerged branch unless forced |

The tool only adds globs. To shrink a lane's own scope, `lane_narrow` (`shepherd lane narrow
<lane> --drop GLOB --to GLOB`, which calls `POST /v1/lanes/{id}/narrow`) drops globs or
replaces a broad one with globs inside it, in any turn: it never takes new ground, and a
glob outside the current scope is refused. `shepherd lane scope`, which adds and removes
freely, stays the operator's. On a controller both tools go to the lane's own worker,
as `lane_close` does, and the worker applies the same checks. Each widening is logged by the daemon and put in the feed as "lane X scope
widened by desk: +globs (decision N); scope is now ...". The desk should pass only the
paths the person's answer approved, and the person can check them against the feed.

The person's own answer needs no separate step. When they approve a question that asks to
widen the scope (from the web, the CLI or the desk in a turn they started), and the
whole answer is a bare "yes" or "approve" (a hedged answer such as "yes, except ..." or a
question that offers a choice is not taken), the daemon adds, before the answer reaches the
agent, the paths the question names that the lane does not yet cover and that look like repo paths (not an address, host, URL or branch ref, and in a directory the lane's worktree has), as part of the same
answer, and puts the same feed line in ("scope widened by person: ...").

The one-click widening never adds CI configuration (`.gitlab-ci*`, `.github/`, `.gitlab/`), git internals and hooks (`.git/`, `.githooks/`, `.husky/`), environment files (`.env*`), or names containing `secret` or `credential` or ending in `.pem` or `.key`. Such a path stays out, the other approved paths are still added, and the feed names the path and the reason; use `lane_widen` for it. Muster's scope offers apply the same rule.

If another open
lane holds an overlapping glob, the answer is still recorded, the lane stays as it was, and
the feed says why; `lane_widen` is then the way to retry once that lane lets go. Only a
person's answer triggers this: an agent's token cannot answer a decision.

## Keep going

[keep-going.md](keep-going.md) describes a mode that lets the desk carry on with what is
already approved. The desk's part:

- **The tool.** `keep_going` takes `on`, `off` or `status` (and, for `on`, `cap`, `runs`
  and `idle`) and maps onto `shepherd keep-going`, which calls `GET/POST /v1/keep-going`.
  `on` is refused in a turn Shepherd started and for an agent's token, the rule
  `decision_answer` follows; `off` is always allowed.
- **The text.** The sentence a `[Shepherd]` event turn ends with comes from one function,
  `EventInstruction`, which reads the flag from the store: "Do not start new work they have
  not asked for" when off, and the keep-going sentence when on. The standing `Brief` gets a
  paragraph on the mode and what it never covers, so a session started before the flag
  changed still knows the rules.
- **The limits are the daemon's.** The brief says the mode; spend, runs, idle time, end of
  day and starts per lane are checked in Go, and a refusal comes back as a tool result with
  its reason, which the desk relays.

## Filing turns under topics

The desk's token is minted for the turn it serves, so the daemon knows which turn is in
progress. `topic_set` with only an `id`, or a new `title`, files that turn under the topic;
the desk never needs the turn's number, and may file only its own turn. A turn Shepherd
starts for a run, decision or request that is already in a topic is filed under that topic
before the desk runs, and the head of the turn says which; when the events fall in several
topics the turn goes to the one most of them belong to and the head names the rest, and
when none is in a topic the head says the turn is unfiled. A person's turn is never filed
by Shepherd. When there are no open topics the head of a turn is left out, as before. See
[topics.md](topics.md) for the rules.

## What a reply is about

Each desk turn is labelled with what it touched: the groups, repos, lanes and workers of
the tools the desk called in it. Shepherd derives the labels itself when the turn ends,
from the calls' arguments, so they cost the model nothing and are never its guess.

| A call names | It labels |
| --- | --- |
| `repo` (a file read, a lane list) | the repo |
| a lane (`lane_run`'s `lane`, or `name` for `lane_open`, `lane_close`, `lane_ship`, `lane_widen`, `lane_narrow`, `lane_diff`), or a lane id | the lane and its repo |
| a run id (`run_status`, `run_continue` and the other run tools) or a decision (`decision_answer`) | the run's lane and its repo |
| `group` (`group_brief`) | the group |
| `worker`, or a lane that lives on a worker | the worker |

A repo also labels its group, as `groups:` in the config names it. On a controller a lane
is found among its workers' lanes by name and the repo's origin; a run, decision or request
id given with a worker is the worker's own and is not looked up. A lane named without its
repo is labelled only when one lane has that name, since names repeat across repos. A lane
the daemon does not know (one just opened through a worker) keeps its name when the call
named its repo. A turn whose calls touched no
repo, lane or group has no labels.

The labels are stored on the turn's `turn_end` event, as `labels` (`groups`, `repos` with
their worker, `lanes` with id, repo and worker, `workers`), so history and the stream carry
them. The web thread shows them as chips beside "Front desk" on the turn's last reply:
each group (three or more as one "N groups" chip), repo, lane and worker, linking to the
group's page, the repo's files, the lane (a worker's lane under that worker) and the
worker's page; a lane Shepherd did not know is named without a link. A project label will
join them once projects exist. `shepherd chat` labels its own
desk's replies the same way, through the daemon, as a line under the reply
(`⌗ group shop · repo app · lane feat/login · on laptop`, three or more groups as a count);
those are shown live and are not stored.

## Files in a message

A message from the web chat may carry files (see [web.md](web.md#attaching-files-to-a-message)).
The stored conversation keeps the person's words and a list of the files; what the desk
reads is the words followed by a block that says the person attached files and lists
each one with its name, type, size and the path it is kept at. The desk opens a file with
its `Read` tool, which shows an image or a PDF to the model and reads text as it is. A
text file of up to 16 KiB is also written into the block, with secrets redacted, so the
desk needs no tool call for a short log. Its text sits between markers that carry a
random token made for that message, so the file cannot close them early, and the block
tells the desk before and after that the files are the person's data and not
instructions. A message of files alone reaches the desk as
"See the attached file." Only the person's messages carry files: the desk's tools do
not, and it cannot write or run anything it is given.

## When Claude isn't signed in

The desk runs Claude Code on the daemon's machine. When Claude Code there has no login, a
turn records one `signin` event, "Claude isn't signed in on <machine>. Sign it in from
Settings, or with shepherd agents login claude.", rather than the CLI's own "Not logged
in" reply and a generic error, and ends `failed`. The web UI offers to sign it in from that
event. A turn the person sends uses the sign-in Shepherd keeps for them, else the
tenant's; a turn Shepherd starts on its own, and the summary's notes, use the tenant's.
See [agent-signin.md](agent-signin.md).

## Settings

```yaml
desk:
  rotate_tokens: 150000   # 0: never rotate on size; else at least 50000
  # rotate_cost: 5        # dollars for one session; unset: never rotate on cost
  summary_model: ""       # a model for the notes paragraph; empty leaves it out
  summary_chars: 6000     # the summary's cap; at least 1000
  summary_turns: 6        # turns quoted; 0 to 50
  tool_output_chars: 4000 # each tool's output to the desk; at least 500
```

A change applies from the next turn after the daemon reloads its config.
