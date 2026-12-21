# The web UI: what the person may do to a forge from the page

Status: **implemented** for approving a lane's merge request and for attaching files to a chat message; the rest of the web UI is
described in [web-chat.md](web-chat.md), [web-groups.md](web-groups.md),
[web-settings.md](web-settings.md) and [web-daemon-status.md](web-daemon-status.md). Reading
a repo's files (the Files table of repos, a repo's directories with each entry's last commit,
files with linked line numbers, its history and a search, with markdown rendered) is in
[repo-files.md](repo-files.md#web-ui).

## The sidebar

The sidebar lists the views in sections:

| Section | Views |
|---|---|
| (top) | Inbox, Conversation |
| Work | Board, Next up, Groups, Files, Runs, Artifacts |
| Watch | Workers, Timeline, History, Usage |
| (bottom) | Settings, Status |

Groups is the view of each group's work (its repos, lanes, spend and brief); a group's
configuration (its repos, budget and rules) is under Settings, Group config. Workers is the
view of the controller's workers; enrolling one is under Settings, Workers. Collapsed to the
icon rail, each view is its icon and the sections are divided by a line.

## Settings

Settings is a set of sub-pages, each with its own address under `#/settings/`: General,
Tenant, Agents, Workers and Users; under a **Policy** heading Rules, Classifiers, Guardrails,
and Review bots and merging; then Repos and Group config. The sidebar's **Settings** entry
lists them while one is open, and scrolls the open one into view on a short window. The
configuration pages share one draft, so changes staged on several pages are reviewed as one
diff and saved together. What each holds is in [web-settings.md](web-settings.md#the-pages).
Rules, Classifiers, Guardrails and Review bots were top-level views: their old addresses
(`#/rules`, `#/classifiers`, `#/guardrails`, `#/review-bots`) open the Settings page they
moved to.

## Workers

On a controller, **Workers** (`#/workers`) lists each worker with whether it is linked, its
version, its open lanes, the runs going, what waits on you there and what it spent today;
`j`, `k` and Enter move through it, and a selected worker opens in the side panel. Each
worker has a page, `#/workers/<name>`: its link and recent links and drops, an "update
available" note when it runs an older version than the controller, its running and recent
runs, its open lanes by group, its waiting items to answer in place, its repos, its agent
CLIs and their sign-ins, and Revoke and Remove after a confirm. On a daemon that is not a
controller the page says so. See [cluster.md](cluster.md#in-the-web-ui).

## Approving a lane's merge request

The person can approve a lane's merge request from the Lane page's **Changes** tab, while
looking at the lane's diff and gate badge, instead of opening the forge.

The rule does not change: **agents never approve**. Approval is the person's own click in
a browser session, and nothing else can make it.

| Piece | What it does |
|---|---|
| `GET /v1/lanes/{id}/approval` | The merge request read live from the forge: state, head commit, who approved, the head pipeline's status and its `require-approval` job. A forge that cannot approve says so (`supported: false`) with the request's link |
| `POST /v1/lanes/{id}/approve` | Body `{sha}`, the head the person was looking at. Browser sessions only |
| Who may call it | A browser session. The front desk's token, an agent's token and the operator token (the CLI's) are refused with 403. There is no CLI command and no MCP tool for it, so the desk cannot be handed it |
| Stale head | The daemon refuses (409) when the request's head is not `sha`, and passes `sha` to the forge, which refuses too, so the approval is for the diff that was shown |
| Record | A `mr` feed line, "approved by the person from the web at `<sha>`", with the lane; and an action event in the desk's thread, so the desk is told without starting a turn |
| Pipeline | The forge does not judge a pipeline again on an approval, and `require-approval` holds the merge until it passes. After a successful approval the daemon retries that job when it has failed or was canceled; if it cannot, the approval stands and the page says to retry it on the forge |

The approver is whoever the forge CLI on the daemon's machine is signed in as. What counts
as a sign-off is still decided by the repo's `require-approval` job
(`MERGE_APPROVAL_OWNERS`, and the author rule), not by this page.

### Forges

GitLab is supported. GitHub is not read as a lane's forge yet; a lane on a forge Shepherd
cannot approve through shows "Approval is not available for this forge" and the merge
request's link when there is one.

### Not yet

The feed line reuses the `mr` kind. A dedicated kind (so the thread and history could mark
a human approval distinctly) needs `internal/store` and `internal/api/events.go`, and is
tracked in Next up.

## Attaching files to a message

The chat box takes files three ways: paste them (a screenshot from the clipboard, or
copied files), drop them on the box, or press **Attach**. Each file uploads as it is added
and waits as a chip with its name and size, with a small preview for an image; **Send** is
off while one is still uploading, and a file may go without words. Remove a chip to leave
the file out.

| Limit | Value |
|---|---|
| One file | 10 MiB |
| One message | 5 files, 25 MiB |
| Refused | programs, scripts and archives (by content and by name), empty files, and types the desk cannot read |

The box checks the limits first and says why in words; the daemon checks again by what the
file really is, not by the type the browser claims. In the thread an image shows inline
(a click opens it whole) and any other file shows as a `▤` chip with its name and size
that downloads it. Files are part of the message they were sent with, so reloading the
page, or opening the thread in another browser, shows them again.

The daemon keeps each file by the hash of its bytes in `attachments/` under the Shepherd
home, so one file sent twice is stored once. A file uploaded but never sent is forgotten
after a day, and a file whose message has aged out of the conversation is removed with it; the daemon checks hourly.
What the desk is told is in [desk.md](desk.md#files-in-a-message).
