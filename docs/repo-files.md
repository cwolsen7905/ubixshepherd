# Reading a repo's files

Shepherd reads the files of a managed repo without changing anything: a directory's
entries and a file's text, at one commit. It reads git's objects, never the checkout on
disk, so what you see is what is committed, and nothing outside the repo's tree can be
named. A controller reads a worker's repos the same way, through the worker's link.

Editing a file is not done here: a change goes through a lane (its own branch and
worktree) and lands by merge request like any other work, so the repo's rules apply.

## CLI

```
shepherd repo files <repo> [path] [--ref R] [--lane L] [--workspace W] [--json]
shepherd repo cat <repo> <path> [--ref R] [--lane L] [--offset N] [--limit N] [--max BYTES] [--workspace W] [--json]
shepherd repo search <repo> <pattern> [path] [--ref R] [--lane L] [--regex] [--ignore-case] [--max N] [--workspace W] [--json]
```

`<repo>` is the repo's name in its workspace or its path, as `shepherd repo list` shows
it; `--workspace` picks one when two workspaces have a repo by that name.

**`repo files`** lists a directory (the repo's root by default): directories first, then
files by name, with each file's size. A directory ends in `/`, a symlink in `@`, and a
submodule says so.

```
$ shepherd repo files app src
app/src at origin/main (1a2b3c4d5e6f)
deep/
main.go  1.2 KiB
```

**`repo cat`** prints one file's text exactly as committed. A binary file, or one over
160 KiB, is not printed: the command names its size and exits 1. `--json` gives the
answer as the API does, with `binary` or `too_large` set instead of the text.

With `--offset`, `--limit` or `--max`, `repo cat` prints a part of the file: lines from
`--offset` (from 1), at most `--limit` of them and `--max` bytes (at most 160 KiB). A part
always holds at least one line, cut at `--max` on a character's boundary when that line
alone is longer. Standard error then says which lines it printed, of how many, and the
line to read on from. A part can be read from a file of up to 8 MiB.

**`repo search`** prints the lines of the repo's text files that match, each with its
path and line number: the pattern is a fixed string, or with `--regex` an extended
regular expression; `--ignore-case` matches any case; a path narrows it to a directory or
a file. At most 200 lines are printed (fewer with `--max`), each cut to 300 bytes, and
the output says when more match. Binary files are skipped. It is `git grep` at the commit,
so it never reads the checkout on disk.

Both work against a daemon on another machine (`--host`), and through a controller to
one of its workers (`--worker NAME`), like the other reads.

## What is read

| You pass | It reads |
|---|---|
| Nothing | The repo's base branch as of its last fetch: `origin/<base_branch>`, else the local `<base_branch>`. No fetch is made. |
| `--ref R` | That branch, tag or commit, in the repo. |
| `--lane L` | That open lane's worktree at its `HEAD`: its committed work, not what is uncommitted. |
| `--lane L --ref R` | That ref, read in the lane's worktree. |

Every answer names the ref it read and the commit it resolved to, so two reads can be
compared.

## Limits and checks

- A path is relative to the repo's root and cleaned (`./src/` is `src`). An absolute
  path, a drive letter, a backslash, a NUL or any `..` component is refused with 400,
  never cleaned away.
- A ref is a plain name: letters, digits and `._/+-`, at most 255 characters, not
  starting with `-`. `..`, `@{`, `~`, `^` and `:` are refused, so a ref cannot become an
  option or a range.
- A path is looked up by git in the commit's tree, which follows no symlink. A symlink is
  listed as one and never read through, whether it points inside the repo or out of it,
  and nothing below one is found. A submodule is listed, not entered.
- Text is returned for a file of at most 160 KiB that is valid UTF-8 with no NUL byte.
  The cap keeps a file's text within one answer through a worker's link (1 MiB) even
  when every byte is escaped as JSON, which can make it six times longer.
- File contents are never written to the daemon's log.

## API

All are reads open to the operator, the desk and browser sessions (a viewer's role is
enough), and refused to an agent's worker token: an agent reads its own tree itself.

| Route | Answer |
|---|---|
| `GET /v1/repos/{id}/files?path=&ref=&lane=` | The directory: `ref`, `commit`, `lane` when read in one, `path`, and `entries` (`name`, `path`, `kind` of `dir`, `file`, `symlink` or `submodule`, `size`, `executable`) |
| `GET /v1/repos/{id}/file?path=&ref=&lane=` | The file: `ref`, `commit`, `lane`, `path`, `size`, `executable`, and `text`, or `binary` or `too_large` |
| `GET /v1/repos/{id}/file?path=&offset=&limit=&max=` | A part of the file, as above, with `from`, `to`, `lines` (the file's), `more` when lines follow, and `cut` when its one line was cut |
| `GET /v1/repos/{id}/search?q=&path=&regex=1&icase=1&max=&ref=&lane=` | The matching lines: `ref`, `commit`, `pattern`, `path`, `hits` (`path`, `line`, `text`, `cut`), and `more` |

`lane_id=` names the lane by id instead of `lane=`; passing both is refused. A path, ref
or lane that is not there is 404, and a read to change (a bad path or ref, a directory
read as a file, a closed lane) is 400.

A repo or lane of another tenant answers as one that does not exist. Through a
controller, `GET /v1/cluster/workers/{name}/read/repos/{id}/files?...` is the worker's own
answer, as for the other reads in [cluster.md](cluster.md#reading-a-worker); a caller
reads only the workers of its own tenant.

## MCP tools

`repo_files`, `repo_search` and `repo_cat` map onto the three commands, with `repo`,
`path`, `ref` and `lane` arguments, and the search's `pattern`, `regex`, `ignore_case`
and `max`. They are read-only, and the front desk may call them. `repo_cat` always reads
a part: from `offset` (default 1), at most `limit` lines, and never more than 32 KiB at a
time, so a reader that pays for every character (the front desk) searches first and reads
only the lines it needs. On a controller each goes to the worker that holds the repo
([desk.md](desk.md#on-a-controller)).
