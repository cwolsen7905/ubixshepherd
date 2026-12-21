// The parts of a repo's file pages around what they show: the path bar with its copy
// button and search, the commit line, and the ref picker. Each choice is an address, so
// Back undoes it.
import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { go, href as routes, type RepoFilesTarget } from '../router'
import { useToast } from '../ui'
import { useNow } from '../hooks'
import { since } from '../format'
import { crumbs } from './paths'
import { FilesError, isUnsupported, type CommitInfo, type RefInfo, type RefList } from './api'

/** The target without what only one view of it carries. */
export function base(t: RepoFilesTarget): RepoFilesTarget {
  return { repo: t.repo, path: t.path, ...(t.ref ? { ref: t.ref } : {}), ...(t.lane ? { lane: t.lane } : {}), ...(t.workspace ? { workspace: t.workspace } : {}), ...(t.worker ? { worker: t.worker } : {}) }
}

/** Copies text, and says so in a toast. */
export function useCopy() {
  const toast = useToast()
  return (text: string, what: string) => {
    const done = () => toast(`Copied the ${what}`, 'ok')
    const failed = () => toast(`The ${what} could not be copied: the browser refused`, 'bad')
    try {
      navigator.clipboard.writeText(text).then(done, failed)
    } catch {
      failed()
    }
  }
}

/** A small ghost button that copies text. */
export function CopyButton({ text, what, children }: { text: string; what: string; children: ReactNode }) {
  const copy = useCopy()
  return (
    <button type="button" className="sh-btn sh-btn--ghost sh-btn--sm" data-component="CopyButton" title={text} onClick={() => copy(text, what)}>
      {children}
    </button>
  )
}

/** The repo, then each directory down to the path, each a link but the last; a copy button; and the search box. */
export function PathBar({ t, children }: { t: RepoFilesTarget; children?: ReactNode }) {
  const parts = crumbs(t.path)
  const at = { ...base(t), path: '' }
  return (
    <div className="sh-repo-pathbar" data-component="RepoPathBar">
      <nav className="sh-repo-crumbs" aria-label="Path" data-component="RepoCrumbs">
        {parts.length === 0 && !t.view ? <span aria-current="page">{t.repo}</span> : <a href={routes.repoFiles(at)}>{t.repo}</a>}
        {parts.map((c, i) => (
          <span key={c.path}>
            <span className="sh-repo-crumbs-sep" aria-hidden="true">/</span>
            {i === parts.length - 1 && !t.view ? <span aria-current="page">{c.name}</span> : <a href={routes.repoFiles({ ...at, path: `${c.path}/` })}>{c.name}</a>}
          </span>
        ))}
      </nav>
      {parts.length > 0 && <CopyButton text={parts[parts.length - 1]?.path ?? ''} what="path">Copy path</CopyButton>}
      <span className="sh-repo-pathbar-end">{children}</span>
    </div>
  )
}

/** The search box: a fixed string, any case, under the directory shown. */
export function SearchBox({ t, dir }: { t: RepoFilesTarget; dir: string }) {
  const [draft, setDraft] = useState(t.q ?? '')
  const [seen, setSeen] = useState(t.q ?? '')
  if (seen !== (t.q ?? '')) {
    setSeen(t.q ?? '')
    setDraft(t.q ?? '')
  }
  return (
    <form
      role="search"
      className="sh-repo-search"
      data-component="RepoSearchBox"
      onSubmit={(e) => {
        e.preventDefault()
        const q = draft.trim()
        if (q) go(routes.repoFiles({ ...base(t), path: dir ? `${dir}/` : '', view: 'search', q }))
      }}
    >
      <input
        className="sh-input"
        type="search"
        value={draft}
        aria-label={dir ? `Search in ${dir}` : 'Search this repo'}
        placeholder={dir ? `Search in ${dir}/` : 'Search this repo'}
        onChange={(e) => setDraft(e.target.value)}
      />
    </form>
  )
}

/** The short form of a commit id. */
export const short = (sha: string) => sha.slice(0, 8)

/**
 * The commit a path was last changed in, as forges put it over a listing: its short id (a
 * link that reads the path at it), subject, author and age, and History. `got` is the read,
 * undefined while it loads.
 */
export function CommitLine({ t, got, worker }: { t: RepoFilesTarget; got?: { data?: CommitInfo | null; error?: FilesError }; worker?: string }) {
  const now = useNow()
  const history = routes.repoFiles({ ...base(t), view: 'history' })
  let body: ReactNode
  if (!got) body = <span className="faint">Reading the last commit</span>
  else if (got.error) body = <span className="faint">{isUnsupported(got.error) ? `${worker ?? 'This daemon'} runs a version that does not report commits.` : `The last commit could not be read: ${got.error.message}`}</span>
  else if (!got.data) body = <span className="faint">No commit has touched this path.</span>
  else {
    const c = got.data
    body = (
      <>
        <a className="sh-repo-sha" href={routes.repoFiles({ ...base(t), lane: undefined, ref: c.commit })} title={`Read at ${c.commit}`}>{short(c.commit)}</a>
        <span className="sh-repo-commit-subject" title={c.subject}>{c.subject}</span>
        <span className="sh-repo-commit-by">
          {c.author} · <time dateTime={c.date} title={c.date}>{since(c.date, now) || 'just now'} ago</time>
        </span>
      </>
    )
  }
  return (
    <div className="sh-repo-commit" data-component="RepoCommitLine">
      {body}
      <a className="sh-repo-commit-history" href={history}>History</a>
    </div>
  )
}

/** One choice of the ref picker. */
interface Choice {
  key: string
  label: string
  group: string
  hint?: string
  pick: Pick
}

type Pick = { ref?: string; lane?: string }

/**
 * Where the page reads: the default branch, an open lane, a branch or tag, or a ref typed in.
 * `refs` is the refs read (undefined while it loads); `lanes` the repo's open lanes.
 */
export function RefPicker({ t, current, refs, lanes, worker }: {
  t: RepoFilesTarget
  current: string
  refs?: { data?: RefList; error?: FilesError }
  lanes: string[]
  worker?: string
}) {
  const now = useNow()
  const [open, setOpen] = useState(false)
  const [find, setFind] = useState('')
  const [cursor, setCursor] = useState(0)
  const root = useRef<HTMLSpanElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const input = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (!open) return
    input.current?.focus()
    const away = (e: MouseEvent) => {
      if (root.current && !root.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', away)
    return () => document.removeEventListener('mousedown', away)
  }, [open])

  const choices = useMemo(() => {
    const out: Choice[] = [{ key: 'default', label: 'Default branch', group: 'Default', pick: {} }]
    const date = (r: RefInfo) => (r.date ? `${since(r.date, now) || 'just now'} ago` : undefined)
    for (const l of lanes) out.push({ key: `lane ${l}`, label: l, group: 'Open lanes', hint: 'its HEAD', pick: { lane: l } })
    for (const r of refs?.data?.remote ?? []) out.push({ key: `ref ${r.name}`, label: r.name, group: 'Branches', hint: date(r), pick: { ref: r.name } })
    for (const r of refs?.data?.branches ?? []) out.push({ key: `ref ${r.name}`, label: r.name, group: 'Local branches', hint: date(r), pick: { ref: r.name } })
    for (const r of refs?.data?.tags ?? []) out.push({ key: `ref ${r.name}`, label: r.name, group: 'Tags', hint: date(r), pick: { ref: r.name } })
    return out
  }, [lanes, refs, now])
  const want = find.trim().toLowerCase()
  const shown = useMemo(() => {
    const hits = want ? choices.filter((c) => c.key !== 'default' && c.label.toLowerCase().includes(want)) : choices
    const typed = find.trim()
    return typed && !hits.some((c) => c.label === typed) ? [...hits, { key: `typed ${typed}`, label: typed, group: 'Typed', hint: 'read at this ref', pick: { ref: typed } }] : hits
  }, [choices, want, find])
  const at = Math.min(cursor, Math.max(0, shown.length - 1))

  const choose = (p: Pick) => {
    setOpen(false)
    setFind('')
    go(routes.repoFiles({ repo: t.repo, path: t.path, workspace: t.workspace, worker: t.worker, ...(t.view ? { view: t.view, q: t.q } : {}), ...p }))
  }
  const onKey = (e: KeyboardEvent) => {
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      setOpen(false)
      trigger.current?.focus()
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      setCursor(Math.max(0, Math.min(shown.length - 1, at + (e.key === 'ArrowDown' ? 1 : -1))))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      const c = shown[at]
      if (c) choose(c.pick)
    }
  }
  const isCurrent = (c: Choice) => (c.pick.lane ? c.pick.lane === t.lane : c.pick.ref ? c.pick.ref === t.ref && !t.lane : !t.ref && !t.lane)

  let group = ''
  return (
    <span ref={root} className="ui-popover-anchor" data-component="RefPicker">
      <button ref={trigger} type="button" className="sh-btn sh-repo-ref" aria-expanded={open} aria-haspopup="dialog" onClick={() => setOpen((o) => !o)} title="Read at another branch, tag, lane or commit">
        <span className="faint">{t.lane ? 'Lane' : 'At'}</span> <span className="sh-repo-ref-name">{current}</span> <span aria-hidden="true">▾</span>
      </button>
      {open && (
        <div className="ui-popover sh-repo-refs" role="dialog" aria-label="Read at" onKeyDown={onKey}>
          <input
            ref={input}
            className="sh-input"
            value={find}
            placeholder="Find a branch, tag or lane, or type a commit"
            aria-label="Find a ref"
            onChange={(e) => {
              setFind(e.target.value)
              setCursor(0)
            }}
          />
          {refs?.error && (
            <p className="sh-repo-refs-note">
              {isUnsupported(refs.error) ? `${worker ?? 'This daemon'} runs a version that does not list branches and tags: type one.` : `Branches and tags could not be read: ${refs.error.message}`}
            </p>
          )}
          {!refs && <p className="sh-repo-refs-note">Reading branches and tags</p>}
          <ul className="sh-repo-refs-list" role="listbox" aria-label="Refs">
            {shown.map((c, i) => {
              const head = c.group !== group ? c.group : ''
              group = c.group
              return (
                <li key={c.key} role="presentation">
                  {head && head !== 'Default' && <div className="sh-repo-refs-group" role="presentation">{head}</div>}
                  <button
                    type="button"
                    role="option"
                    aria-selected={i === at}
                    className={`sh-repo-refs-item${i === at ? ' is-selected' : ''}`}
                    onMouseEnter={() => setCursor(i)}
                    onClick={() => choose(c.pick)}
                  >
                    <span className="sh-repo-refs-label">{c.label}</span>
                    <span className="sh-repo-refs-hint">{isCurrent(c) ? 'reading now' : c.hint}</span>
                  </button>
                </li>
              )
            })}
          </ul>
          {refs?.data?.more?.length ? <p className="sh-repo-refs-note">Only the newest 200 of each kind are listed: type a name to read another.</p> : null}
        </div>
      )}
    </span>
  )
}
