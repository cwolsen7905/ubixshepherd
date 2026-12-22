# `shepherd chat`: the shell escape

`shepherd chat` is the terminal front desk. Besides talking to the desk and running slash
commands (`/help` lists them), a line that starts with `!` runs as a shell command.

## What it does

| You type | What runs |
| --- | --- |
| `!<command>` | `<command>` in the workspace root |
| `!@<lane> <command>` | `<command>` in that open lane's worktree |
| `!@<repo>/<lane> <command>` | the same, when the lane name is used in more than one repo |

- **Who runs it:** the chat client itself, on your machine, with your shell (`$SHELL -c`,
  `/bin/sh` if it is unset; `cmd /C` on Windows). It is never sent to the desk. The desk
  still has no shell: it runs with `--disallowedTools Edit Write Bash`, and this does not
  change that.
- **Lanes:** the lane is looked up through the daemon among the workspace's open lanes.
  An unknown or closed lane is an error and nothing runs; an ambiguous name lists the
  `repo/lane` forms to use.
- **Output:** stdout, stderr and the exit code appear in the thread as a `$` entry, drawn
  differently from the desk's and agents' messages. A running command's latest output shows
  above the input. Output is redacted like other displayed text. The thread shows the
  last 30 lines; the whole output (up to 1 MiB) is in the Ctrl-O transcript.
- **Ctrl-C** stops the running command (and what it started), not the chat. With nothing
  running, Ctrl-C quits as before.
- **The desk is told:** the command, its directory, its exit code and the tail of its
  output (the last 20 lines, redacted) are put at the top of **your next message to the
  desk**, as context marked as something the person ran, so the desk can act on the
  result. A command does not start a desk turn of its own. Up to the last five commands are
  carried; each is sent once.

## Keep going

`/keep-going on` and `/keep-going off` set keep-going mode through the daemon's endpoint,
as `/model` sets the model: typing it is a turn the person started, so the daemon accepts
it. The chat reads the mode with its panel, and the event text it sends the desk follows it
(see [keep-going.md](keep-going.md)). The desk can also turn the mode on when asked in
words, and off at any time.

## The dock and groups

The dock under the thread sorts by urgency. When the daemon lists groups and more than
one has items, a lane carries its group: `shop/feat-login`. The counts row stays global.

`/dock` opens the whole dock full screen. There, `p` (or `/group`) groups it by group,
each with a header such as `shop  3 open · 1 running · 1 waiting · $1.20`; the keys `1` to
`9` fold a group, and `/group collapse <group>` and `/group expand <group>` do the same
from the input (`ungrouped`, or the old `unassigned`, names the repos in no group).
`/group on` and `/group off` set grouping without toggling. The choice and the folded groups are kept in
the daemon's settings, so the next chat starts as you left it. Ungrouped shows only when
it has something in the dock. A group's spend shows in this view, not in the compact dock.

A group at 80% of its budget cap gets a row of its own in the dock for as long as it
lasts, and one at a hard cap that is reached shows it as `runs held`. See
[web-groups.md](web-groups.md) for how groups are built.

## Questions from the front desk

The desk's open questions (see [desk-questions.md](desk-questions.md)) wait in the dock
beside decisions, as `Q12 question: ...`, and are answered the same way: Tab moves to one,
which shows the question, its numbered options and the desk's recommendation; a number
picks (one without a recommendation, or that sounds destructive, waits for Enter), and
Enter with no pick starts `/reply 12 ` in the input for your own words. `/reply <question>
<option number or words>` answers from the input. A question the daemon's front desk asked
(the web's) goes back to that desk as a reply to it; one this chat's desk asked goes to
this desk, quoted as `[Replying to your question 12: ...]`, and is marked answered with
your words. A question the dock does not hold open is refused, never guessed at, and one
whose answer cannot be delivered or recorded goes back in the dock with the reason.

## Labels under a reply

After each desk turn the chat prints a line naming what the turn touched, such as
`⌗ group shop · repo app · lane feat/login · on laptop`, derived from the tools the desk
called (see [desk.md](desk.md#what-a-reply-is-about)). A turn that touched no repo has none.

## What it does not do

- **Interactive programs** (editors, pagers, anything that reads the terminal) are not
  supported. The command gets no stdin, and runs with `PAGER=cat` and `GIT_PAGER=cat`.
- One command runs at a time; a second `!` while one runs is refused.
- Nothing here is in the web UI.
