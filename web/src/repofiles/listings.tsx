// What a repo's file page lists: a directory's entries with the last commit of each, a
// path's history, and a search's hits grouped by file. Each list takes j, k and Enter.
import { Fragment, useCallback, useMemo, type ReactNode } from 'react'
import { go, href as routes, type RepoFilesTarget } from '../router'
import { EmptyState, GroupHeader } from '../ui'
import { useListKeys } from '../workers/parts'
import { useNow } from '../hooks'
import { since } from '../format'
import { isUnsupported, type DirCommits, type FileEntry, type FileHistory, type FileList, type FileSearch, FilesError } from './api'
import { base, short } from './parts'
import { sizeWords } from './paths'

const GLYPH: Record<FileEntry['kind'], string> = { dir: '▾', file: '▤', symlink: '▤', submodule: '▾' }
const KIND_WORD: Record<FileEntry['kind'], string> = { dir: 'directory', file: 'file', symlink: 'symlink, not followed', submodule: 'submodule, not entered' }

function ago(iso: string | undefined, now: number) {
  if (!iso) return ''
  return `${since(iso, now) || 'just now'} ago`
}

/** A row's attributes for the keyboard cursor. */
function rowProps(selected: boolean) {
  return { className: `sh-repo-table-row${selected ? ' is-selected' : ''}`, 'aria-selected': selected || undefined }
}

/**
 * A directory as forges list it: directories first, each entry with the subject and age of
 * the last commit that touched it, and a file's size. `commits` is that read, undefined
 * while it loads.
 */
export function DirTable({ t, list, commits, worker }: {
  t: RepoFilesTarget
  list: FileList
  commits?: { data?: DirCommits; error?: FilesError }
  worker?: string
}) {
  const now = useNow()
  const link = useCallback((path: string) => routes.repoFiles({ ...base(t), path }), [t])
  const up = list.path ? (list.path.includes('/') ? `${list.path.slice(0, list.path.lastIndexOf('/'))}/` : '') : null
  const rows = useMemo(
    () => [
      ...(up !== null ? [{ name: '..', path: up, kind: 'dir' as const, up: true } as FileEntry & { up: boolean }] : []),
      ...list.entries.map((e) => ({ ...e, up: false, path: e.kind === 'dir' ? `${e.path}/` : e.path })),
    ],
    [list.entries, up],
  )
  const openable = (k: FileEntry['kind']) => k === 'dir' || k === 'file'
  const enter = useCallback((i: number) => {
    const r = rows[i]
    if (r && openable(r.kind)) go(link(r.path))
  }, [rows, link])
  const keys = useListKeys(rows.length, enter, true)
  const note = commits?.error
    ? isUnsupported(commits.error)
      ? `${worker ?? 'This daemon'} runs a version that does not report each entry’s last commit.`
      : `The last commits could not be read: ${commits.error.message}`
    : commits?.data?.partial
      ? 'Some entries were last changed longer ago than Shepherd looks back.'
      : ''
  return (
    <section className="sh-repo-table" aria-label={`Files in ${list.path || t.repo}`} data-component="RepoDir" onKeyDown={keys.onKeyDown}>
      {list.entries.length === 0 && <EmptyState title="This directory is empty." />}
      <table>
        <thead className="visually-hidden">
          <tr>
            <th scope="col">Name</th>
            <th scope="col">Last commit</th>
            <th scope="col">Changed</th>
            <th scope="col">Size</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => {
            const entries = commits?.data?.entries
            const c = !r.up && entries && Object.hasOwn(entries, r.name) ? entries[r.name] : undefined
            const name = (
              <>
                <span className="sh-repo-glyph" aria-hidden="true">{r.up ? '▴' : GLYPH[r.kind]}</span>
                <span className="sh-repo-name">{r.up ? '..' : r.name}</span>
                {r.kind === 'dir' && !r.up && <span className="sh-repo-slash" aria-hidden="true">/</span>}
              </>
            )
            return (
              <tr key={r.path || '..'} {...rowProps(keys.cursor === i)} data-kind={r.kind}>
                <td className="sh-repo-cell-name">
                  {openable(r.kind) ? (
                    <a href={link(r.path)} title={r.up ? 'The directory above' : r.path} aria-label={r.up ? '.. up one directory' : `${r.name}, ${KIND_WORD[r.kind]}`}>{name}</a>
                  ) : (
                    <span title={r.path}>{name}</span>
                  )}
                  {r.executable && <span className="sh-tag">executable</span>}
                  {(r.kind === 'symlink' || r.kind === 'submodule') && <span className="sh-repo-kind">{KIND_WORD[r.kind]}</span>}
                </td>
                <td className="sh-repo-cell-commit">
                  {c ? (
                    <a href={routes.repoFiles({ ...base(t), lane: undefined, ref: c.commit, path: r.path })} title={`${short(c.commit)} by ${c.author}: ${c.subject}`}>{c.subject}</a>
                  ) : !commits && !r.up ? (
                    <span className="faint" aria-hidden="true">·</span>
                  ) : null}
                </td>
                <td className="sh-repo-cell-age">{c && <time dateTime={c.date} title={c.date}>{ago(c.date, now)}</time>}</td>
                <td className="sh-repo-cell-size">{r.kind === 'file' || r.kind === 'symlink' ? sizeWords(r.size ?? 0) : ''}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
      {note && <p className="sh-repo-table-note">{note}</p>}
    </section>
  )
}

/** The commits that touched a path, newest first: each reads the path at that commit. */
export function HistoryList({ t, got, worker }: { t: RepoFilesTarget; got: { data?: FileHistory; error?: FilesError }; worker?: string }) {
  const now = useNow()
  const commits = useMemo(() => got.data?.commits ?? [], [got.data])
  const to = useCallback((sha: string) => routes.repoFiles({ ...base(t), lane: undefined, ref: sha }), [t])
  const enter = useCallback((i: number) => {
    const c = commits[i]
    if (c) go(to(c.commit))
  }, [commits, to])
  const keys = useListKeys(commits.length, enter, true)
  if (got.error) {
    return (
      <p className="sh-repo-table-note" role={isUnsupported(got.error) ? undefined : 'alert'}>
        {isUnsupported(got.error) ? `${worker ?? 'This daemon'} runs a version that does not report a path’s history.` : `The history could not be read: ${got.error.message}`}
      </p>
    )
  }
  // Commits by day, as forges group them.
  const days: { day: string; items: { c: (typeof commits)[number]; i: number }[] }[] = []
  commits.forEach((c, i) => {
    const day = new Date(c.date).toLocaleDateString(undefined, { year: 'numeric', month: 'long', day: 'numeric' })
    const last = days[days.length - 1]
    if (last?.day === day) last.items.push({ c, i })
    else days.push({ day, items: [{ c, i }] })
  })
  return (
    <section className="sh-repo-history" aria-label={`History of ${t.path ? t.path.replace(/\/$/, '') : t.repo}`} data-component="RepoHistory" onKeyDown={keys.onKeyDown}>
      {commits.length === 0 && <EmptyState title="No commit has touched this path." />}
      {days.map((d) => (
        <Fragment key={d.day}>
          <GroupHeader label={d.day} hint={`${d.items.length} ${d.items.length === 1 ? 'commit' : 'commits'}`} />
          <ul className="sh-repo-table sh-repo-history-list">
            {d.items.map(({ c, i }) => (
              <li key={c.commit} {...rowProps(keys.cursor === i)}>
                <a className="sh-repo-history-subject" href={to(c.commit)} title={c.subject}>{c.subject}</a>
                <span className="sh-repo-history-by">
                  {c.author} · <time dateTime={c.date} title={c.date}>{ago(c.date, now)}</time>
                </span>
                <code className="sh-repo-sha" title={c.commit}>{short(c.commit)}</code>
              </li>
            ))}
          </ul>
        </Fragment>
      ))}
      {got.data?.more && <p className="sh-repo-table-note">Only the newest {commits.length} commits are listed.</p>}
    </section>
  )
}

/** A hit's text with each match of the pattern marked, in any case. */
function marked(text: string, pattern: string): ReactNode {
  const want = pattern.toLowerCase()
  if (!want) return text
  const low = text.toLowerCase()
  const out: ReactNode[] = []
  let from = 0
  for (let i = low.indexOf(want); i >= 0; i = low.indexOf(want, i + want.length)) {
    out.push(text.slice(from, i), <mark key={i} className="sh-repo-hit">{text.slice(i, i + want.length)}</mark>)
    from = i + want.length
  }
  out.push(text.slice(from))
  return out
}

/** A search's hits, grouped by file, each line a link to it. */
export function SearchHits({ t, got }: { t: RepoFilesTarget; got: { data?: FileSearch; error?: FilesError } }) {
  const hits = useMemo(() => got.data?.hits ?? [], [got.data])
  const lineTo = useCallback((path: string, line: number) => routes.repoFiles({ ...base(t), path, line: String(line) }), [t])
  const enter = useCallback((i: number) => {
    const h = hits[i]
    if (h) go(lineTo(h.path, h.line))
  }, [hits, lineTo])
  const keys = useListKeys(hits.length, enter, true)
  if (got.error) return <p className="sh-repo-table-note" role="alert">The search could not be run: {got.error.message}</p>
  const files: { path: string; items: { h: (typeof hits)[number]; i: number }[] }[] = []
  hits.forEach((h, i) => {
    const last = files[files.length - 1]
    if (last?.path === h.path) last.items.push({ h, i })
    else files.push({ path: h.path, items: [{ h, i }] })
  })
  const files_ = files.length
  return (
    <section className="sh-repo-results" aria-label="Search results" data-component="RepoSearchHits" onKeyDown={keys.onKeyDown}>
      <p className="sh-repo-results-sum">
        {hits.length === 0
          ? <>Nothing matches <code>{t.q}</code>{t.path ? <> in <code>{t.path}</code></> : null}.</>
          : <>{hits.length}{got.data?.more ? '+' : ''} {hits.length === 1 ? 'line' : 'lines'} in {files_} {files_ === 1 ? 'file' : 'files'} match <code>{t.q}</code>{t.path ? <> in <code>{t.path}</code></> : null}{got.data?.more ? ': only the first are shown, narrow the search to see the rest' : ''}.</>}
      </p>
      {files.map((f) => (
        <article key={f.path} className="sh-file-viewer sh-repo-results-file">
          <header className="sh-file-viewer-head">
            <a className="sh-repo-results-path" href={routes.repoFiles({ ...base(t), path: f.path })}>{f.path}</a>
            <span className="faint">{f.items.length} {f.items.length === 1 ? 'line' : 'lines'}</span>
          </header>
          <ol className="sh-repo-results-lines">
            {f.items.map(({ h, i }) => (
              <li key={h.line} {...rowProps(keys.cursor === i)}>
                <a className="sh-repo-results-n" href={lineTo(h.path, h.line)} aria-label={`${h.path} line ${h.line}`}>{h.line}</a>
                <code className="sh-repo-results-text">{marked(h.text, t.q ?? '')}{h.cut ? ' …' : ''}</code>
              </li>
            ))}
          </ol>
        </article>
      ))}
    </section>
  )
}
