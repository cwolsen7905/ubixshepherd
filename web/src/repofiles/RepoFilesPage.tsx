// A repo's files, read-only: `#/repos/<repo>/files/<path>`, or a worker's repo under
// `#/workers/<name>/repos/...`, laid out as a forge shows a repo: a header with where and at
// what it is read, the path with the commit that last changed it, then a directory's entries
// (each with its last commit) and readme, or a file with its toolbar. History and Search are
// views of the same address. Loaded on its own, so its libraries never weigh on the board.
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { go, href as routes, type RepoFilesTarget } from '../router'
import { useSnapshot } from '../state/context'
import { BackLink, pageExit } from '../components/BackLink'
import { PageHeader, PageTabs, pageTabIds } from '../ui/PageHeader'
import { EmptyState, ErrorState, LoadingRows } from '../ui'
import { useClusterWork, workerOf } from '../workers/work'
import { FilesError, isDirectoryRefusal, lastCommits, listCommits, listDir, listRefs, listRepos, readFile, routeRead, searchRepo, type FileList, type FileRead, type ReadRoute, type RepoRef } from './api'
import { useNow } from '../hooks'
import { since } from '../format'
import { bare, dirOf, nameOf, pickReadme } from './paths'
import { base, CommitLine, PathBar, RefPicker, SearchBox, short } from './parts'
import { DirTable, HistoryList, SearchHits } from './listings'
import { FileBody, FileView } from './FileView'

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

type Header = (meta?: ReactNode, actions?: ReactNode, tabs?: ReactNode) => ReactNode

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
        <PageHeader back={<BackLink />} {...pageExit(undefined)} handleEscape title={<Title t={t} />} />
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

  const header: Header = (meta, actions, tabs) => (
    <PageHeader
      back={<BackLink />}
      {...pageExit(undefined)}
      handleEscape
      title={<Title t={t} />}
      meta={meta}
      actions={actions}
      tabs={tabs}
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

/** The page's title: the repo's name, a link to its top once below it. */
function Title({ t }: { t: RepoFilesTarget }) {
  return (
    <span className="sh-repo-title" data-component="RepoTitle">
      {t.path || t.view ? <a href={routes.repoFiles({ repo: t.repo, path: '', workspace: t.workspace, worker: t.worker, ref: t.ref, lane: t.lane })}>{t.repo}</a> : t.repo}
    </span>
  )
}

/** Where the read stands: the lane or ref it names. */
function currentName(t: RepoFilesTarget, src?: { ref: string; lane?: string }): string {
  if (t.lane) return t.lane
  if (t.ref) return t.ref
  return src?.ref ?? 'default branch'
}

const VIEWS = [
  { id: 'files', label: 'Files' },
  { id: 'history', label: 'History' },
  { id: 'search', label: 'Search' },
]

function Browse({ t, worker, route, repo, header }: { t: RepoFilesTarget; worker?: string; route?: ReadRoute; repo: RepoRef; header: Header }) {
  const at = useMemo(() => ({ ...(t.ref ? { ref: t.ref } : {}), ...(t.lane ? { lane: t.lane } : {}) }), [t.ref, t.lane])
  const wantDir = t.path === '' || t.path.endsWith('/')
  const atKey = `${worker ?? ''}|${repo.id}|${t.ref ?? ''}|${t.lane ?? ''}`
  const view = t.view ?? 'files'
  const shown = useRead<Shown | null>(view === 'files' ? `${atKey}|${t.path}` : `none ${atKey}`, async () => {
    if (view !== 'files') return null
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
  const isDir = shown?.data?.kind === 'dir'
  const dirPath = shown?.data?.kind === 'dir' ? shown.data.list.path : wantDir || view !== 'files' ? bare(t.path) : ''
  // The last commit of the path shown, its entries' last commits, and the refs: each its own read, so one slow or
  // unsupported read never holds up the listing.
  const last = useRead(view === 'files' ? `last ${atKey}|${bare(t.path)}` : 'last none', () => (view === 'files' ? listCommits(worker, repo.id, bare(t.path), at, 1).then((h) => h.commits[0] ?? null) : Promise.resolve(null)))
  const entries = useRead(isDir ? `entries ${atKey}|${dirPath}` : 'entries none', () => (isDir ? lastCommits(worker, repo.id, dirPath, at) : Promise.resolve(undefined)))
  const refs = useRead(`refs ${worker ?? ''}|${repo.id}`, () => listRefs(worker, repo.id, {}))
  const history = useRead(view === 'history' ? `history ${atKey}|${bare(t.path)}` : 'history none', () => (view === 'history' ? listCommits(worker, repo.id, bare(t.path), at, 50) : Promise.resolve(undefined)))
  const search = useRead(view === 'search' && t.q ? `search ${atKey}|${bare(t.path)}|${t.q}` : 'search none', () => (view === 'search' && t.q ? searchRepo(worker, repo.id, bare(t.path), at, t.q) : Promise.resolve(undefined)))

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

  const src = shown?.data ? (shown.data.kind === 'dir' ? shown.data.list : shown.data.file) : (history?.data ?? search?.data ?? refs?.data)
  const lanes = useLaneNames(t.repo, repo.id, worker, t.lane)
  const meta = (
    <>
      {repo.workspace && <span>Workspace {repo.workspace}</span>}
      {worker ? <FromWorker worker={worker} route={route} /> : <span>On this daemon</span>}
      {src && (
        <span>
          {src.lane ? <>Lane {src.lane} at </> : 'At '}
          <code>{src.ref}</code> <code title={src.commit}>{short(src.commit)}</code>
        </span>
      )}
      <span>{lanes.length} open {lanes.length === 1 ? 'lane' : 'lanes'}</span>
      <span>Read-only</span>
    </>
  )
  const actions = (
    <>
      <RefPicker t={t} current={currentName(t, src)} refs={refs} lanes={lanes} worker={worker} />
      <WorkerPick t={t} worker={worker} route={route} />
    </>
  )
  const tabs = (
    <PageTabs
      base="repo-files"
      label="View"
      tabs={VIEWS}
      value={view}
      onChange={(id) => go(routes.repoFiles({ ...base(t), path: id === 'search' && !wantDir && !isDir ? (dirOf(t.path) ? `${dirOf(t.path)}/` : '') : t.path, ...(id === 'files' ? {} : { view: id as 'history' | 'search' }), ...(id === 'search' && t.q ? { q: t.q } : {}) }))}
    />
  )

  let body: ReactNode
  if (view === 'history') {
    body = history?.data || history?.error ? <HistoryList t={t} got={history} worker={worker} /> : <LoadingRows />
  } else if (view === 'search') {
    body = !t.q ? (
      <EmptyState title="Search this repo’s text files.">Type what to look for above: a fixed string, matched in any case, under the directory shown.</EmptyState>
    ) : search?.data || search?.error ? (
      <SearchHits t={t} got={search} />
    ) : (
      <LoadingRows />
    )
  } else if (!shown) body = <LoadingRows />
  else if (shown.error) body = <ErrorState what={t.path ? bare(t.path) : t.repo} error={readError(shown.error)} back={{ href: routes.repoFiles({ ...base(t), path: '' }), label: `${t.repo} at the top` }} />
  else if (shown.data?.kind === 'dir') {
    const { list, readme } = shown.data
    body = (
      <>
        <DirTable t={t} list={list} commits={entries?.data || entries?.error ? entries : undefined} worker={worker} />
        {readme instanceof FilesError && <p className="faint">The readme could not be read: {readme.message}</p>}
        {readme && !(readme instanceof FilesError) && (
          <article className="sh-file-viewer sh-repo-readme" aria-label={nameOf(readme.path)} data-component="RepoReadme">
            <header className="sh-repo-file-bar">
              <a className="sh-repo-file-id" href={fileHref(readme.path)}><span aria-hidden="true">▤</span> {nameOf(readme.path)}</a>
            </header>
            <FileBody file={readme} fileHref={fileHref} readSvg={readSvg} />
          </article>
        )}
      </>
    )
  } else if (shown.data?.kind === 'file') {
    const file = shown.data.file
    body = <FileView key={`${file.path}|${file.commit}|${t.ref ?? ''}|${t.lane ?? ''}|${t.line ?? ''}`} t={t} file={file} fileHref={fileHref} readSvg={readSvg} />
  }

  const lastGot = last ? (last.error ? { error: last.error } : { data: last.data ?? null }) : undefined
  return (
    <div className="page page-wide sh-repo-files" data-component="RepoFilesPage">
      {header(meta, actions, tabs)}
      <div className="sh-repo-body" role="tabpanel" {...pageTabPanel(view)}>
        <PathBar t={t}>
          <SearchBox t={t} dir={view === 'files' && !isDir && !wantDir ? dirOf(t.path) : dirPath} />
        </PathBar>
        {view === 'files' && <CommitLine t={t} got={lastGot} worker={worker} />}
        {body}
      </div>
    </div>
  )
}

function pageTabPanel(view: string) {
  const ids = pageTabIds('repo-files', view)
  return { id: ids.panel, 'aria-labelledby': ids.tab }
}

/** Where a worker's content came from: "from macbook-pro · fetched 4m ago", the rule that chose it on hover. */
function FromWorker({ worker, route }: { worker: string; route?: ReadRoute }) {
  const now = useNow()
  const fetched = route?.worker === worker ? route.fetched : undefined
  return (
    <span data-component="RepoFilesFrom" title={route?.worker === worker ? `Read from ${worker}: ${route.why}` : `Read from ${worker}`}>
      from {worker}
      {fetched ? ` · fetched ${since(fetched, now)} ago` : route?.worker === worker ? ' · never fetched' : ''}
    </span>
  )
}

function readError(e: FilesError): string {
  if (e.status === 404) return `${e.message}. The path, ref or lane is not there.`
  return e.message
}

/** When more than one online worker holds the repo, which one to read; unpinned, the controller's rule chooses. */
function WorkerPick({ t, worker, route }: { t: RepoFilesTarget; worker?: string; route?: ReadRoute }) {
  const now = useNow()
  const candidates = route?.candidates ?? []
  if (candidates.length < 2 || t.lane) return null
  return (
    <label className="sh-repo-worker">
      <span className="faint">Worker</span>
      <select
        aria-label="Worker"
        value={t.worker ?? ''}
        onChange={(e) => go(routes.repoFiles({ repo: t.repo, path: t.path, workspace: t.workspace, ...(t.ref ? { ref: t.ref } : {}), ...(t.view ? { view: t.view, q: t.q } : {}), ...(e.target.value ? { worker: e.target.value } : {}) }))}
      >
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
  )
}

/** The names of the repo's open lanes, here or on the worker, with the one read even when it is not among them. */
function useLaneNames(repo: string, repoId: number, worker: string | undefined, current?: string): string[] {
  const snap = useSnapshot()
  const work = useClusterWork()
  const names = worker
    ? (workerOf(work, worker)?.lanes ?? []).filter((l) => l.lane.repo_id === repoId && l.lane.state === 'open').map((l) => l.lane.name)
    : snap.lanes.filter((l) => l.repo === repo && l.state === 'open').map((l) => l.name)
  return current && !names.includes(current) ? [...names, current] : names
}

export default RepoFilesPage
