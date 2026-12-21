# Reading a repo's files

Shepherd reads the files of a managed repo without changing anything: a directory's
entries and a file's text, at one commit. It reads git's objects, never the checkout on
disk, so what you see is what is committed, and nothing outside the repo's tree can be
named. A controller reads a worker's repos the same way, through the worker's link.

Editing a file is not done here: a change goes through a lane (its own branch and
worktree) and lands by merge request like any other work, so the repo's rules apply.

## Web UI

**Files** is a table of every repo to read, this daemon's own and those on its workers, one
row per name: the repo with its workspace and remote (`git.example/acme/app`), its group, where
it is read from (this daemon, and each worker that holds it, `●` online or `○` offline), the
last commit on its default branch (the branch, subject, author and age) and its open lanes.
The box over it filters by name, group, remote or worker; `j`, `k` and Enter move and open.
A worker's version that does not report commits says so in the row. A lane's worktree,
with what is not yet committed, is still read at `#/files?lane=<id>`, from a lane's **Files**
tab.

The web UI reads a repo's files on their own page, at `#/repos/<repo>/files/<path>`, and a
worker's repo at `#/workers/<name>/repos/<repo>/files/<path>`, through the controller. The
repo is its name; when two workspaces have a repo by that name, the page asks which and adds
`?workspace=`. A path ending in `/` is a directory. `?ref=` reads a branch, tag or commit
and `?lane=` an open lane's `HEAD`, as the API does. Each choice is an address, so Back
undoes it.

The page is laid out as a forge shows a repo. Its header names the repo, its workspace, where
the content came from and at which ref and commit, and the repo's open lanes, with:

- **At** (the ref picker): the default branch, the repo's open lanes, its branches on
  origin, local branches and tags (from `refs`, the newest first), found by typing; Enter on
  text that names none reads that ref or commit.
- **Worker**, when more than one online worker holds the repo (below).
- **Files**, **History** and **Search**, each a view of the same address (`?view=history`,
  `?view=search&q=`).

Under it, the path bar: the path as links, **Copy path**, and a search box for the directory
shown. On Files, the commit that last changed the path sits over what it lists: its short id
(which reads the path at that commit), subject, author, age and **History**.

| You open | The page shows |
|---|---|
| A directory | Its entries in a table, directories first: each with the subject and age of the last commit that changed it (a link that reads it at that commit) and a file's size (`j`, `k` and Enter move and open), then its readme rendered as forges show it: `README.md` first, then another readme |
| A markdown file | The file rendered, with **Rendered** and **Source**, and beside a document with three headings or more, on a wide window, an outline that scrolls to each |
| Another text file | Its lines numbered and lightly highlighted by its name (Go, TypeScript, JavaScript, JSON, YAML, shell, Python, CSS, HTML and XML, markdown, diff, SQL, INI and TOML, Dockerfile, Makefile); a file over 64 KiB is shown plain |
| A binary file, or one over 160 KiB | That it is not shown, why, and its size |
| History | The commits that changed the path (at most 50), by day: each its subject, author, age and short id, opening the path at that commit |
| Search | The lines of the text files under the directory that hold the words, in any case (at most 200), by file, each line a link to it with the match marked |

A file's bar gives its line count, size and language, and **Wrap** (long lines wrap instead
of scrolling), **Raw** (the text alone in a new tab), **Copy path** and **Copy permalink**
(the page's address read at the commit, so it shows the same text later). Each line number
is a link: `?L=12` marks line 12 and scrolls to it, and a shift-click on another number marks
the range (`?L=12-20`). An address with `L` opens a markdown file at its source.

A worker of an older version does not serve `commits`, `last-commits` or `refs`: the page
reads the files as before and says, where each would be, that the worker's version does not
report it; the ref picker then offers the lanes and a typed ref.

Markdown is rendered as GitHub-flavoured markdown: tables, task lists (ticked boxes nobody
can change), fenced code highlighted by its language, strikethrough and bare URLs as links.
A repo's content is untrusted, so the rendered file passes DOMPurify before it reaches the
page:

- Scripts, event handlers, styles and `style` attributes, frames, forms, media and inline
  SVG are dropped, as are a file's own `id`, `name`, `class` and `data-` attributes, so it
  cannot pose as part of the page. Safe HTML a readme uses, such as `<details>` and
  `<kbd>`, stays.
- A relative link opens the file it names in the same repo and ref, resolved against the
  file's directory (`/x` is the repo's root); a link that climbs out of the repo has no
  target. A `#heading` link scrolls to that heading. A link to another site opens in a new
  tab with `rel="noopener noreferrer"`; `javascript:` and other schemes are dropped.
- Images: the file reads serve text only, so an image file of the repo is shown as a link
  to it that says so. An SVG file is text, so it is read and shown as an image. An image
  on another site is never fetched: it is a link that says it was not loaded. A `data:`
  image stays.

On a controller, a repo this daemon does not have is read on a worker that does: the
page says where the content came from (`from macbook-pro · fetched 4m ago`, the rule that
chose it on hover), and when more than one online worker holds the repo it offers
**Worker** to pick another; picking one puts the worker in the address. Files lists every
repo to read, this daemon's own and those on its workers.

### Which worker

A read of a repo's files on a controller goes where the cluster's route sends it
([cluster.md](cluster.md#which-worker)): a lane's files to the lane's own worker, a worker
the person picks to that worker, and anything else to the tenant's primary worker for the
repo while it is online, else the worker that fetched it last. The page asks
`GET /v1/cluster/route?for=read&origin=<repo>` (`origin` may be the repo's name on the
workers), which adds to the route's answer when the chosen worker last fetched the repo
(`fetched`) and every online worker holding it (`candidates`, the chosen one first, each
with its fetch time and whether it is the primary).

Entry points: a repo's name on Groups and on a group's page, a repo on a worker in the
side panel, a lane's **Files** tab (its own files at its `HEAD`), a worker's lane page, and
the Files page. The markdown renderer (markdown-it), DOMPurify and the highlighter
(highlight.js) load with these pages only, never with the board.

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
| `GET /v1/repos/{id}/commits?path=&max=&ref=&lane=` | The commits that touched the path (the whole repo when none), newest first: `commits` (`commit`, `author`, `date`, `subject`), at most `max` (20 by default, at most 100), and `more` |
| `GET /v1/repos/{id}/last-commits?path=&ref=&lane=` | The last commit that touched each entry of the directory: `entries`, by the entry's name, each a commit as above, and `partial` when the walk stopped first |
| `GET /v1/repos/{id}/refs?ref=&lane=` | The branches and tags a read can name: `remote` (branches on origin, as `origin/<name>`), `branches` (local ones, a lane's among them) and `tags`, each with `name`, `kind`, `commit` and `date`, the newest first and at most 200 of each (`more` names a kind with more), and the `ref` and `commit` the read names |

`lane_id=` names the lane by id instead of `lane=`; passing both is refused. A path, ref
or lane that is not there is 404, and a read to change (a bad path or ref, a directory
read as a file, a closed lane) is 400.

The history reads walk git's history from the read's commit and follow no rename: a path's
commits are those that changed what is at that path now. `last-commits` walks the history
once for the whole directory and stops when every entry is found, or after 5000 commits or
10 seconds, when it answers `partial` with the entries it found. At most two walks run at
once on a daemon, and reads of one directory at one commit share a walk. A whole answer is
kept in memory by commit and path, since a commit's history never changes; a partial one is
kept for a minute.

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
