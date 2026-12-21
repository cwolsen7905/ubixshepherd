# Reading a repo's files

Shepherd reads the files of a managed repo without changing anything: a directory's
entries and a file's text, at one commit. It reads git's objects, never the checkout on
disk, so what you see is what is committed, and nothing outside the repo's tree can be
named. A controller reads a worker's repos the same way, through the worker's link.

Editing a file is not done here: a change goes through a lane (its own branch and
worktree) and lands by merge request like any other work, so the repo's rules apply.

## Web UI

The web UI reads a repo's files on their own page, at `#/repos/<repo>/files/<path>`, and a
worker's repo at `#/workers/<name>/repos/<repo>/files/<path>`, through the controller. The
repo is its name; when two workspaces have a repo by that name, the page asks which and adds
`?workspace=`. A path ending in `/` is a directory. `?ref=` reads a branch, tag or commit
and `?lane=` an open lane's `HEAD`, as the API does; **Read at** picks the base branch or
one of the repo's open lanes, and **Ref** takes a ref typed in. Each choice is an address,
so Back undoes it.

| You open | The page shows |
|---|---|
| A directory | Its entries, directories first, each with its size or kind (`j`, `k` and Enter move and open), and its readme rendered under them as forges show it: `README.md` first, then another readme |
| A markdown file | The file rendered, with **View source** for its text as numbered lines |
| Another text file | Its lines numbered and lightly highlighted by its name (Go, TypeScript, JavaScript, JSON, YAML, shell, Python, CSS, HTML and XML, markdown, diff, SQL, INI and TOML, Dockerfile, Makefile); a file over 64 KiB is shown plain |
| A binary file, or one over 160 KiB | That it is not shown, why, and its size |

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

When more than one online worker holds a repo, a read of its files goes to one by a single
rule, the same for the web UI and the front desk (`GET /v1/cluster/route?for=read&repo=` or
`&origin=`, in the caller's tenant):

1. A lane's files (`lane=`) come from the worker the lane is on.
2. A worker the caller names (`worker=`) is used when it is online with the repo, else the
   answer is `409`.
3. Else the repo's primary worker, when it is online with the repo:
   `repos.<name>.primary_worker`, else `cluster.primary_worker`, from the tenant's settings
   ([config.md](config.md#cluster-cluster)).
4. Else the online worker whose last fetch of the repo is the most recent, then by name.
   A worker reports when it last fetched each repo (its `FETCH_HEAD`) with its repos.

The answer names the worker, why, the worker's name for the repo and when it fetched it,
and every online worker holding it (`candidates`, the chosen one first, each with its
fetch time and whether it is the primary). A name that two different origins answer to is
refused with `409`: name the origin.

Entry points: a repo's name on Groups and on a group's page, a repo on a worker in the
side panel, a lane's **Files** tab (its own files at its `HEAD`), a worker's lane page, and
the Files page. The markdown renderer (markdown-it), DOMPurify and the highlighter
(highlight.js) load with these pages only, never with the board.

## CLI

```
shepherd repo files <repo> [path] [--ref R] [--lane L] [--workspace W] [--json]
shepherd repo cat <repo> <path> [--ref R] [--lane L] [--workspace W] [--json]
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

Both are reads open to the operator, the desk and browser sessions (a viewer's role is
enough), and refused to an agent's worker token: an agent reads its own tree itself.

| Route | Answer |
|---|---|
| `GET /v1/repos/{id}/files?path=&ref=&lane=` | The directory: `ref`, `commit`, `lane` when read in one, `path`, and `entries` (`name`, `path`, `kind` of `dir`, `file`, `symlink` or `submodule`, `size`, `executable`) |
| `GET /v1/repos/{id}/file?path=&ref=&lane=` | The file: `ref`, `commit`, `lane`, `path`, `size`, `executable`, and `text`, or `binary` or `too_large` |

`lane_id=` names the lane by id instead of `lane=`; passing both is refused. A path, ref
or lane that is not there is 404, and a read to change (a bad path or ref, a directory
read as a file, a closed lane) is 400.

A repo or lane of another tenant answers as one that does not exist. Through a
controller, `GET /v1/cluster/workers/{name}/read/repos/{id}/files?...` is the worker's own
answer, as for the other reads in [cluster.md](cluster.md#reading-a-worker); a caller
reads only the workers of its own tenant.

## MCP tools

`repo_files` and `repo_cat` map onto the two commands, with `repo`, `path`, `ref` and
`lane` arguments. They are read-only, and the front desk may call them.
