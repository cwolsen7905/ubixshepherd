// A repo's files, read-only: `#/repos/<repo>/files/<path>`, or a worker's repo under
// `#/workers/<name>/repos/...`. A directory lists its entries with its readme rendered under
// them, as forges show it; a markdown file is rendered, any other text file numbered and
// lightly highlighted. Loaded on its own, so its libraries never weigh on the board.
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { go, href as routes, type RepoFilesTarget } from '../router'
import { useSnapshot } from '../state/context'
import { BackLink, pageExit } from '../components/BackLink'
import { PageHeader } from '../ui/PageHeader'
import { Button, EmptyState, ErrorState, ListRow, LoadingRows, Tabs } from '../ui'
import { useListKeys } from '../workers/parts'
import { useClusterWork, workerOf } from '../workers/work'
import { FilesError, isDirectoryRefusal, listDir, listRepos, readFile, routeRead, type FileEntry, type FileList, type FileRead, type ReadRoute, type RepoRef } from './api'
import { useNow } from '../hooks'
import { since } from '../format'
import { bare, crumbs, isMarkdown, nameOf, pickReadme, sizeWords } from './paths'
import { CodeView, MarkdownView } from './views'

type Shown =
  | { kind: 'dir'; list: FileList; readme?: FileRead | FilesError }
  | { kind: 'file'; file: FileRead }

/** One async read keyed by `key`: the answer, the error, or neither while it loads. */
function useRead<T>(key: string, fn: () => Promise<T>): { key: string; data?: T; error?: FilesError } | undefined {
  const [got, setGot] = useState<{ key: string; data?: T; error?: FilesError }>()
  useEffect(() => {
    let live = true
    fn().then(
      (data) => live && setGot({ key, data }),
      (e: unknown) => live && setGot({ key, error: e instanceof FilesError ? e : new FilesError(0, String(e)) }),
    )
    return () => {
      live = false
    }
    // The key names everything the read depends on.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
  return got?.key === key ? got : undefined
}

type Header = (meta?: ReactNode, actions?: ReactNode) => ReactNode

/**
 * Where the page reads: a worker named in the address, this daemon's own repo of that
 * name, or else the worker the controller chooses for the read (a lane's own worker, the
 * repo's primary worker, or the freshest copy).
 */
type Source = { worker?: string; route?: ReadRoute }

export function RepoFilesPage(t: RepoFilesTarget) {
  const key = `${t.worker ?? ''}|${t.repo}|${t.workspace ?? ''}|${t.lane ?? ''}`
  const source = useRead<Source>(key, async () => {
    if (t.worker) {
      // The route only says how fresh the worker's copy is and who else has it: a daemon that is no controller answers none.
      const route = await routeRead({ repo: t.repo, worker: t.worker, ...(t.lane ? { lane: t.lane } : {}) }).catch(() => undefined)
      return { worker: t.worker, ...(route ? { route } : {}) }
    }
    const here = await listRepos()
    if (here.some((r) => r.name === t.repo && (!t.workspace || r.workspace === t.workspace))) return {}
    try {
      const route = await routeRead({ repo: t.repo, ...(t.lane ? { lane: t.lane } : {}) })
      return { worker: route.worker, route }
    } catch (e) {
      // No worker has it either: the page says there is no such repo here.
      if (e instanceof FilesError && (e.status === 404 || e.status === 400)) return {}
      throw e
    }
  })
  if (!source || source.error) {
    return (
      <div className="page page-wide sh-repo-files" data-component="RepoFilesPage">
        <PageHeader back={<BackLink />} {...pageExit(undefined)} handleEscape title={<Crumbs t={t} />} />
        {source?.error ? <ErrorState what={`Where ${t.repo} is read`} error={source.error.message} /> : <LoadingRows />}
      </div>
    )
  }
  return <Resolved key={source.data?.worker ?? ''} t={t} worker={source.data?.worker} route={source.data?.route} />
}

function Resolved({ t, worker, route }: { t: RepoFilesTarget; worker?: string; route?: ReadRoute }) {
  const name = route?.repo || t.repo
  const repos = useRead(`repos ${worker ?? ''}`, () => listRepos(worker))
  const matches = (repos?.data ?? []).filter((r) => r.name === name && (!t.workspace || r.workspace === t.workspace))
  const repo = matches.length === 1 ? matches[0] : undefined
  const on = worker ? ` on ${worker}` : ''

  const header: Header = (meta, actions) => (
    <PageHeader
      back={<BackLink />}
      {...pageExit(undefined)}
      handleEscape
      title={<Crumbs t={t} />}
      meta={meta}
      actions={actions}
    />
  )

  let body
  if (!repos) body = <LoadingRows />
  else if (repos.error) body = <ErrorState what={`The repos${on}`} error={repos.error.message} />
  else if (matches.length === 0) {
    body = (
      <EmptyState title={`No repo named ${t.repo}${on}.`}>
        Shepherd reads only the repos it manages{t.workspace ? ` in workspace ${t.workspace}` : ''}. <code>shepherd repo list</code> names them.
      </EmptyState>
    )
  } else if (!repo) {
    body = (
      <EmptyState title={`More than one workspace has a repo named ${t.repo}.`}>
        Pick one:{' '}
        {matches.map((r) => (
          <a key={r.id} href={routes.repoFiles({ ...t, workspace: r.workspace })}>
            {r.workspace}{' '}
          </a>
        ))}
      </EmptyState>
    )
  }
  if (body) return <div className="page page-wide sh-repo-files" data-component="RepoFilesPage">{header()}{body}</div>
  return <Browse t={t} worker={worker} route={route} repo={repo as RepoRef} header={header} />
}

/** The repo, then each directory down to the path, each a link but the last. */
function Crumbs({ t }: { t: RepoFilesTarget }) {
  const parts = crumbs(t.path)
  const at = { ...t, path: '' }
  return (
    <span className="sh-repo-crumbs" data-component="RepoCrumbs">
      {parts.length === 0 ? <span>{t.repo}</span> : <a href={routes.repoFiles(at)}>{t.repo}</a>}
      {parts.map((c, i) => (
        <span key={c.path}>
          <span className="sh-repo-crumbs-sep" aria-hidden="true">/</span>
          {i === parts.length - 1 ? <span>{c.name}</span> : <a href={routes.repoFiles({ ...t, path: `${c.path}/` })}>{c.name}</a>}
        </span>
      ))}
    </span>
  )
}

function Browse({ t, worker, route, repo, header }: { t: RepoFilesTarget; worker?: string; route?: ReadRoute; repo: RepoRef; header: Header }) {
  const at = useMemo(() => ({ ...(t.ref ? { ref: t.ref } : {}), ...(t.lane ? { lane: t.lane } : {}) }), [t.ref, t.lane])
  const wantDir = t.path === '' || t.path.endsWith('/')
  const key = `${worker ?? ''}|${repo.id}|${t.path}|${t.ref ?? ''}|${t.lane ?? ''}`
  const shown = useRead<Shown>(key, async () => {
    const dir = async (): Promise<Shown> => {
      const list = await listDir(worker, repo.id, bare(t.path), at)
      const r = pickReadme(list.entries)
      const readme = r ? await readFile(worker, repo.id, r.path, at).catch((e: unknown) => (e instanceof FilesError ? e : new FilesError(0, String(e)))) : undefined
      return { kind: 'dir', list, ...(readme ? { readme } : {}) }
    }
    if (wantDir) return dir()
    try {
      return { kind: 'file', file: await readFile(worker, repo.id, t.path, at) }
    } catch (e) {
      if (isDirectoryRefusal(e)) return dir()
      throw e
    }
  })

  // Links inside a rendered file keep the repo, worker and what is read at.
  const fileHref = useCallback((path: string) => routes.repoFiles({ repo: t.repo, worker: t.worker, workspace: t.workspace, ref: t.ref, lane: t.lane, path }), [t.repo, t.worker, t.workspace, t.ref, t.lane])
  const readSvg = useCallback(
    async (path: string) => {
      const f = await readFile(worker, repo.id, path, at)
      if (f.binary || f.too_large) throw new FilesError(0, `${path} is not text`)
      return f.text
    },
    [worker, repo.id, at],
  )

  const src = shown?.data ? (shown.data.kind === 'dir' ? shown.data.list : shown.data.file) : undefined
  const meta = (
    <span>
      {src ? (
        <>
          {src.lane ? <>Lane {src.lane} at </> : 'At '}
          <code>{src.ref}</code> <code title={src.commit}>{src.commit.slice(0, 12)}</code>
        </>
      ) : (
        'Reading'
      )}
      {worker && <FromWorker worker={worker} route={route} />} · Read-only.
    </span>
  )

  return (
    <div className="page page-wide sh-repo-files" data-component="RepoFilesPage">
      {header(meta, <Picker t={t} worker={worker} route={route} repoId={repo.id} />)}
      {!shown ? (
        <LoadingRows />
      ) : shown.error ? (
        <ErrorState what={t.path ? bare(t.path) : t.repo} error={readError(shown.error)} back={{ href: routes.repoFiles({ ...t, path: '' }), label: `${t.repo} at the top` }} />
      ) : shown.data?.kind === 'dir' ? (
        <DirView t={t} list={shown.data.list} readme={shown.data.readme} fileHref={fileHref} readSvg={readSvg} />
      ) : shown.data ? (
        <FileView file={shown.data.file} fileHref={fileHref} readSvg={readSvg} />
      ) : null}
    </div>
  )
}

/** Where a worker's content came from: "from macbook-pro · fetched 4m ago", the rule that chose it on hover. */
function FromWorker({ worker, route }: { worker: string; route?: ReadRoute }) {
  const now = useNow()
  const fetched = route?.worker === worker ? route.fetched : undefined
  return (
    <span data-component="RepoFilesFrom" title={route?.worker === worker ? `Read from ${worker}: ${route.why}` : `Read from ${worker}`}>
      {' '}· from {worker}
      {fetched ? ` · fetched ${since(fetched, now)} ago` : route?.worker === worker ? ' · never fetched' : ''}
    </span>
  )
}

function readError(e: FilesError): string {
  if (e.status === 404) return `${e.message}. The path, ref or lane is not there.`
  return e.message
}

const GLYPH: Record<FileEntry['kind'], string> = { dir: '▾', file: '▤', symlink: '▤', submodule: '▾' }

function entrySub(e: FileEntry): string {
  if (e.kind === 'dir') return 'directory'
  if (e.kind === 'symlink') return 'symlink, not followed'
  if (e.kind === 'submodule') return 'submodule, not entered'
  return [sizeWords(e.size ?? 0), e.executable ? 'executable' : ''].filter(Boolean).join(' · ')
}

function DirView({ t, list, readme, fileHref, readSvg }: {
  t: RepoFilesTarget
  list: FileList
  readme?: FileRead | FilesError
  fileHref: (path: string) => string
  readSvg: (path: string) => Promise<string>
}) {
  const up = list.path ? `${list.path.includes('/') ? list.path.slice(0, list.path.lastIndexOf('/')) + '/' : ''}` : null
  const rows = useMemo(
    () => [
      ...(up !== null ? [{ name: '..', path: up, kind: 'dir' as const, up: true }] : []),
      ...list.entries.map((e) => ({ ...e, up: false, path: e.kind === 'dir' ? `${e.path}/` : e.path })),
    ],
    [list.entries, up],
  )
  const openable = (k: FileEntry['kind']) => k === 'dir' || k === 'file'
  const enter = useCallback((i: number) => {
    const r = rows[i]
    if (r && openable(r.kind)) go(fileHref(r.path))
  }, [rows, fileHref])
  const keys = useListKeys(rows.length, enter, true)
  return (
    <>
      <section className="sh-repo-dir" aria-label={`Files in ${list.path || t.repo}`} data-component="RepoDir">
        {list.entries.length === 0 && <EmptyState title="This directory is empty." />}
        <ul className="sh-repo-dir-list" onKeyDown={keys.onKeyDown}>
          {rows.map((r, i) => (
            <li key={r.path || '..'}>
              <ListRow
                variant="file"
                glyph={r.up ? '▴' : GLYPH[r.kind]}
                glyphLabel={r.up ? 'up' : r.kind}
                title={r.up ? '..' : r.name}
                titleAttr={r.up ? 'The directory above' : r.path}
                sub={r.up ? 'up one directory' : entrySub(r as FileEntry)}
                selected={keys.cursor === i}
                href={openable(r.kind) ? fileHref(r.path) : undefined}
              />
            </li>
          ))}
        </ul>
      </section>
      {readme instanceof FilesError && <p className="faint">The readme could not be read: {readme.message}</p>}
      {readme && !(readme instanceof FilesError) && (
        <article className="sh-file-viewer sh-repo-readme" aria-label={nameOf(readme.path)} data-component="RepoReadme">
          <header className="sh-file-viewer-head">
            <a href={fileHref(readme.path)}>{nameOf(readme.path)}</a>
          </header>
          <FileBody file={readme} fileHref={fileHref} readSvg={readSvg} view="rendered" />
        </article>
      )}
    </>
  )
}

function FileBody({ file, fileHref, readSvg, view }: { file: FileRead; fileHref: (path: string) => string; readSvg: (path: string) => Promise<string>; view: 'rendered' | 'source' }) {
  if (file.binary) return <p className="sh-repo-note">This file is binary ({sizeWords(file.size)}), so it is not shown: Shepherd reads only text files.</p>
  if (file.too_large) return <p className="sh-repo-note">This file is {sizeWords(file.size)}, over the 160 KiB Shepherd shows. Read it in a checkout.</p>
  if (file.text === '') return <p className="sh-repo-note">This file is empty.</p>
  if (isMarkdown(file.path) && view === 'rendered') return <MarkdownView text={file.text} path={file.path} href={fileHref} readSvg={readSvg} />
  return <CodeView text={file.text} path={file.path} />
}

function FileView({ file, fileHref, readSvg }: { file: FileRead; fileHref: (path: string) => string; readSvg: (path: string) => Promise<string> }) {
  const [view, setView] = useState<'rendered' | 'source'>('rendered')
  const md = isMarkdown(file.path) && !file.binary && !file.too_large && file.text !== ''
  return (
    <article className="sh-file-viewer sh-repo-file" aria-label={nameOf(file.path)} data-component="RepoFile">
      <header className="sh-file-viewer-head">
        <b title={file.path}>{nameOf(file.path)}</b>
        <span className="faint">{sizeWords(file.size)}{file.executable ? ' · executable' : ''}</span>
        {file.binary && <span className="sh-tag">binary</span>}
        {file.too_large && <span className="sh-tag">too large</span>}
      </header>
      {md ? (
        <Tabs
          label="View"
          value={view}
          onChange={(v) => setView(v === 'source' ? 'source' : 'rendered')}
          items={[
            { id: 'rendered', label: 'Rendered', content: view === 'rendered' ? <FileBody file={file} fileHref={fileHref} readSvg={readSvg} view="rendered" /> : null },
            { id: 'source', label: 'View source', content: view === 'source' ? <FileBody file={file} fileHref={fileHref} readSvg={readSvg} view="source" /> : null },
          ]}
        />
      ) : (
        <FileBody file={file} fileHref={fileHref} readSvg={readSvg} view="source" />
      )}
    </article>
  )
}

/** The base branch, a lane's HEAD, or a ref typed in. Each choice is an address, so Back undoes it. */
function Picker({ t, worker, route, repoId }: { t: RepoFilesTarget; worker?: string; route?: ReadRoute; repoId: number }) {
  const now = useNow()
  const candidates = route?.candidates ?? []
  const [draft, setDraft] = useState(t.ref ?? '')
  const [seen, setSeen] = useState(t.ref ?? '')
  if (seen !== (t.ref ?? '')) {
    setSeen(t.ref ?? '')
    setDraft(t.ref ?? '')
  }
  const pick = (o: { ref?: string; lane?: string }) => {
    go(routes.repoFiles({ repo: t.repo, path: t.path, workspace: t.workspace, worker: t.worker, ...(o.ref ? { ref: o.ref } : {}), ...(o.lane ? { lane: o.lane } : {}) }))
  }
  return (
    <form
      className="sh-repo-pick"
      data-component="RepoFilesPicker"
      onSubmit={(e) => {
        e.preventDefault()
        pick({ ref: draft.trim() })
      }}
    >
      <label>
        <span className="faint">Read at</span>
        <select value={t.lane ?? ''} onChange={(e) => pick({ lane: e.target.value })} aria-label="Lane">
          <option value="">{t.ref ? `Ref ${t.ref}` : 'The base branch'}</option>
          {worker ? <WorkerLanes worker={worker} repoId={repoId} current={t.lane} /> : <LocalLanes repo={t.repo} current={t.lane} />}
        </select>
      </label>
      {candidates.length > 1 && !t.lane && (
        <label>
          <span className="faint">Worker</span>
          <select
            aria-label="Worker"
            value={t.worker ?? ''}
            onChange={(e) => go(routes.repoFiles({ repo: t.repo, path: t.path, workspace: t.workspace, ...(t.ref ? { ref: t.ref } : {}), ...(e.target.value ? { worker: e.target.value } : {}) }))}
          >
            {/* Unpinned, the controller's rule chooses: the primary worker, else the freshest copy. */}
            <option value="">{t.worker ? 'Chosen by rule' : `${worker} (chosen by rule)`}</option>
            {candidates.map((c) => (
              <option key={c.worker} value={c.worker}>
                {c.worker}
                {c.primary ? ' · primary' : ''}
                {c.fetched ? ` · fetched ${since(c.fetched, now)} ago` : ' · never fetched'}
              </option>
            ))}
          </select>
        </label>
      )}
      <label>
        <span className="faint">Ref</span>
        <input value={draft} placeholder="a branch, tag or commit" onChange={(e) => setDraft(e.target.value)} />
      </label>
      <Button type="submit" variant="secondary" size="small">Show</Button>
    </form>
  )
}

function laneOptions(names: string[], current?: string) {
  const all = current && !names.includes(current) ? [...names, current] : names
  return all.map((n) => (
    <option key={n} value={n}>
      Lane {n}
    </option>
  ))
}

function LocalLanes({ repo, current }: { repo: string; current?: string }) {
  const snap = useSnapshot()
  return <>{laneOptions(snap.lanes.filter((l) => l.repo === repo && l.state === 'open').map((l) => l.name), current)}</>
}

function WorkerLanes({ worker, repoId, current }: { worker: string; repoId: number; current?: string }) {
  const work = useClusterWork()
  const names = (workerOf(work, worker)?.lanes ?? []).filter((l) => l.lane.repo_id === repoId && l.lane.state === 'open').map((l) => l.lane.name)
  return <>{laneOptions(names, current)}</>
}

export default RepoFilesPage
