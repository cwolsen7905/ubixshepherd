# Signing an agent CLI in from Shepherd

On a hosted controller the front desk and agent runs use the agent CLI inside the daemon's
container. When that CLI has no login, every desk turn and run fails, and the only fix
used to be an interactive login inside the container, which a team member without
cluster access cannot reach. Shepherd now says plainly when that happens, and takes a key
or token the person pastes, so they can fix it themselves.

Only Claude Code can be signed in this way today. The design is general: another agent CLI
that takes a credential in its environment can be added to the table in
`internal/agentauth`.

## What a missing sign-in looks like

| Where | What Shepherd shows |
|---|---|
| A front desk turn | One event of kind `signin` in the desk's thread, instead of the CLI's made-up reply and a generic error: "Claude isn't signed in on <machine>. Sign it in from Settings, or with shepherd agents login claude." The turn ends `failed`. |
| An agent run | A diagnosis of kind `not_signed_in` with the same words as its summary, and the fixes `sign_in` (the person's) and `retry`. See [run-failures.md](run-failures.md). |

`<machine>` is the daemon's host name: in a pod, the pod's name. Shepherd reads the CLI's
own output to tell: for Claude Code, its `authentication_failed` message or a failed result
saying "Not logged in", "Please run /login", "Invalid API key" or that its OAuth token has
expired. The words in the agent's own work (a tool's output, its reply) are never read for
this.

## What to paste

| Kind | Where it comes from | Given to Claude Code as | Billing |
|---|---|---|---|
| API key (`sk-ant-api...`) | The Anthropic Console | `ANTHROPIC_API_KEY` | The API account |
| Token (`sk-ant-oat...`) | `claude setup-token`, run on any machine where you are logged in to Claude | `CLAUDE_CODE_OAUTH_TOKEN` | Your subscription |

Shepherd tells the kind from the value's prefix and refuses anything else, with a reason
that never repeats the value.

## Signing in

From the web UI: the Sign in panel (below), from the desk's error, a run's failure or Settings. From the CLI, on the
daemon's machine or with `--host` against a hosted daemon:

```sh
shepherd agents                         # each agent: what is kept for you and for this tenant
shepherd agents login claude            # asks for the value without showing it
shepherd agents login claude < token    # or reads the first line of standard input
shepherd agents logout claude
```

The value is read from standard input, never the command line, where `ps` and shell
history would show it. `login` and `logout` take `--scope user` or `--scope tenant`.

| Scope | Who sets it | Used for |
|---|---|---|
| `user` (the default for a signed-in person) | Any member, for themselves | Desk turns they send, and runs started for them |
| `tenant` (the default for the operator token, which is no user) | An admin or owner of the tenant, or the operator token | The tenant's work when the person it is for has none of their own, and work Shepherd starts on its own: desk wake-ups, routed requests with no user |

A viewer can see the status but not sign in. In a pod, the operator token is the
`shepherd` container's: `kubectl -n shepherd exec -i shepherd-0 -c shepherd -- shepherd
agents login claude < token` keeps the tenant's for `default`.

## The Sign in panel

The web UI's side panel for an agent's sign-in (`open=signin:1/claude`), reached from the
desk's `signin` event (its **Sign in** button), from the run failure's **Sign Claude in**
fix, and from the agent's row in Settings, Agents. Its **Open as page** is Settings, Agents
with the panel across the width.

| Part | What it does |
|---|---|
| Kept by Shepherd | What is kept for you and for the tenant: kind and how long ago, never the value, each with **Sign out** (a destructive confirm) where you may remove it |
| Key or token | A password field. As you paste, the kind is told from the prefix (a setup-token token, which uses the subscription of whoever made it, or an API key, billed to that account), or it says the value is neither |
| Who it is for | Just me, or everyone in this tenant; shown only to an admin |
| Sign in | Asks you to confirm the kind, who it is for, and that Shepherd never shows it again; then keeps it, closes the panel and says so in a toast ("Claude is signed in for you."). A refused sign-in leaves the panel open with why; a sign-out leaves it open with what is left |

## How it is kept

| Rule | How |
|---|---|
| Where | A file in the daemon's home, `agent-signins/t<tenant>/<agent>.json` for a tenant's and `agent-signins/t<tenant>/u<user>/<agent>.json` for a user's, mode 0600 in directories of mode 0700. Never in the store, so a store backup does not carry it. |
| Logs and redaction | Never logged. Once set or read, the exact value is added to what `internal/redact` masks, on top of its `sk-ant-` pattern, so agent output, run logs, desk events and error answers that contain it show `[REDACTED]`. |
| Who gets it | Only that agent CLI's process, for work of the tenant: the run's or desk turn's user's sign-in, else the tenant's. The variables the CLI reads a credential from that the daemon's own environment holds (`ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_AUTH_TOKEN`) are dropped from that process, so the one given wins. Nothing is set in the daemon. |
| Other tenants | Shepherd never gives it to another tenant's work or shows it to another tenant: paths are by tenant id, and every route works in the caller's tenant. The route leak suite seeds sign-ins in another tenant and checks no route shows or changes them. |
| The limit | This keeps tenants apart through Shepherd, not against an agent process. Agents of every tenant run as the daemon's OS user, so an agent's shell could read the files under the daemon's home, or another run's environment, as it could read the operator token in `daemon.json` today. Where tenants must not trust each other's agents, give each its own daemon or worker. |
| With none kept | The CLI signs in as it would without Shepherd: its own login in its config directory, or the daemon's environment. |

## The API

| Route | Who | Does |
|---|---|---|
| `GET /v1/agents/signin` | A viewer or above; the front desk may read it | Each agent with `user` (the caller's user, or the person a desk turn is for) and `tenant` (each `{kind, set}` or absent), `for_user`, `can_tenant` and `machine`. Never a value. |
| `POST /v1/agents/{agent}/signin` | A member or above (`scope: tenant` needs an admin) | Keeps `{value, scope}`; answers the agent's status |
| `POST /v1/agents/{agent}/signout` | As above | Forgets `{scope}`'s; answers the agent's status |

`shepherd agents` and the `agent_signins` MCP tool list both, labelled `you` and `this
tenant`, each with its kind and when it was set or `none`. "You" is the caller's user: a
browser's or device token's, and for the front desk the person whose turn it is, so the
desk never says there is no sign-in while that person's own is the one its turns use. No
MCP tool sets or removes a sign-in, and the desk's token cannot.

## Out of scope

Relaying the CLI's interactive `/login` through the web: it needs a terminal and breaks
when the CLI's prompts change.
