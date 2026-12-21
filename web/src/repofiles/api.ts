// Reading a repo's files (docs/repo-files.md), on this daemon or through the controller on
// one of its workers. Read-only; the answer names the ref and commit it read.
import { ApiError, NetworkError, get, qs } from '../api/client'
import { readWorker, WorkerError } from '../workers/api'

export type EntryKind = 'dir' | 'file' | 'symlink' | 'submodule'

export interface FileEntry {
  name: string
  path: string
  kind: EntryKind
  size?: number
  executable?: boolean
}

interface Source {
  lane?: string
  ref: string
  commit: string
}

export interface FileList extends Source {
  path: string
  entries: FileEntry[]
}

export interface FileRead extends Source {
  path: string
  size: number
  executable?: boolean
  binary?: boolean
  too_large?: boolean
  text: string
}

/** A managed repo as `GET /v1/repos` lists it, with only what the pages use. */
export interface RepoRef {
  id: number
  name: string
  workspace?: string
  state: string
  remote?: string
  open_lanes?: number
}

/** Where to read: the repo by name, on this daemon or a worker. */
export interface Where {
  repo: string
  workspace?: string
  worker?: string
}

/** What to read at: a ref, a lane's HEAD, or the base branch when neither. */
export interface At {
  ref?: string
  lane?: string
}

/** A read that failed: the daemon's (or the worker's) status and words. 0 is no answer at all. */
export class FilesError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

function asFilesError(e: unknown): FilesError {
  if (e instanceof FilesError) return e
  if (e instanceof ApiError || e instanceof WorkerError) return new FilesError(e.status, e.message)
  if (e instanceof NetworkError) return new FilesError(0, e.message)
  return new FilesError(0, e instanceof Error ? e.message : String(e))
}

/** One GET of `path` (relative to /v1/), here or on the worker. */
async function read<T>(worker: string | undefined, path: string): Promise<T> {
  try {
    if (!worker) return await get<T>(`/v1/${path}`)
    const a = await readWorker<T>(worker, path)
    if (a.unsupported) throw new FilesError(501, a.note || `${worker} runs a version that serves no reads through the link`)
    if (a.body === undefined) throw new FilesError(0, a.note || `${worker} gave no answer`)
    return a.body
  } catch (e) {
    throw asFilesError(e)
  }
}

/** The managed repos, here or on the worker. */
export async function listRepos(worker?: string): Promise<RepoRef[]> {
  const v = await read<{ repos?: RepoRef[] | null }>(worker, 'repos')
  return (Array.isArray(v?.repos) ? v.repos : []).filter((r) => r.state === 'managed')
}

function query(path: string, at: At): string {
  return qs({ path, ...(at.ref ? { ref: at.ref } : {}), ...(at.lane ? { lane: at.lane } : {}) })
}

export const listDir = (worker: string | undefined, repoId: number, path: string, at: At) =>
  read<FileList>(worker, `repos/${repoId}/files?${query(path, at)}`).then((l) => ({ ...l, entries: Array.isArray(l.entries) ? l.entries : [] }))

export const readFile = (worker: string | undefined, repoId: number, path: string, at: At) =>
  read<FileRead>(worker, `repos/${repoId}/file?${query(path, at)}`)

/** A commit as the history reads give it. */
export interface CommitInfo {
  commit: string
  author: string
  date: string
  subject: string
}

export interface FileHistory extends Source {
  path: string
  commits: CommitInfo[]
  more?: boolean
}

export interface DirCommits extends Source {
  path: string
  entries: Record<string, CommitInfo>
  partial?: boolean
}

export interface RefInfo {
  name: string
  kind: 'remote' | 'branch' | 'tag'
  commit: string
  date?: string
}

export interface RefList extends Source {
  remote: RefInfo[]
  branches: RefInfo[]
  tags: RefInfo[]
  more?: string[]
}

export interface SearchHit {
  path: string
  line: number
  text: string
  cut?: boolean
}

export interface FileSearch extends Source {
  pattern: string
  path?: string
  hits: SearchHit[]
  more?: boolean
}

/** The commits that touched `path` ("" the whole repo), newest first. */
export const listCommits = (worker: string | undefined, repoId: number, path: string, at: At, max = 0) =>
  read<FileHistory>(worker, `repos/${repoId}/commits?${query(path, at)}${max ? `&max=${max}` : ''}`).then((h) => ({ ...h, commits: Array.isArray(h.commits) ? h.commits : [] }))

/** The last commit of each entry of the directory `path`. */
export const lastCommits = (worker: string | undefined, repoId: number, path: string, at: At) =>
  read<DirCommits>(worker, `repos/${repoId}/last-commits?${query(path, at)}`).then((d) => ({ ...d, entries: d.entries && typeof d.entries === 'object' ? d.entries : {} }))

/** The repo's branches on origin, local branches and tags. */
export const listRefs = (worker: string | undefined, repoId: number, at: At) =>
  read<RefList>(worker, `repos/${repoId}/refs?${query('', at)}`).then((r) => ({
    ...r,
    remote: Array.isArray(r.remote) ? r.remote : [],
    branches: Array.isArray(r.branches) ? r.branches : [],
    tags: Array.isArray(r.tags) ? r.tags : [],
  }))

/** The lines of the repo's text files under `path` that hold `pattern`, a fixed string, in any case. */
export const searchRepo = (worker: string | undefined, repoId: number, path: string, at: At, pattern: string) =>
  read<FileSearch>(worker, `repos/${repoId}/search?${query(path, at)}&${qs({ q: pattern, icase: '1' })}`).then((s) => ({ ...s, hits: Array.isArray(s.hits) ? s.hits : [] }))

/**
 * A read the daemon or worker does not serve, because its version is older than the read:
 * a worker refuses a path it does not know over its link (403), and a daemon's router
 * answers one it has no route for with 404 or 405.
 */
export function isUnsupported(e: unknown): boolean {
  if (!(e instanceof FilesError)) return false
  return e.status === 501 || (e.status === 403 && /does not serve/.test(e.message)) || ((e.status === 404 || e.status === 405) && /page not found|method not allowed/i.test(e.message))
}

/** A file read refused because the path is a directory: the page lists it instead. */
export const isDirectoryRefusal = (e: unknown) => e instanceof FilesError && e.status === 400 && /is a directory/.test(e.message)

/** An online worker holding a repo a read could go to. */
export interface ReadCandidate {
  worker: string
  repo: string
  fetched?: string
  primary?: boolean
}

/** Which worker a read of a repo's files goes to, and why (docs/repo-files.md#which-worker). */
export interface ReadRoute {
  worker: string
  why: string
  repo?: string
  fetched?: string
  candidates?: ReadCandidate[]
}

/**
 * Asks the controller which worker serves a read of the repo named `repo`: a lane's own
 * worker, the one named, the repo's primary worker, or the freshest copy.
 */
export async function routeRead(o: { repo: string; lane?: string; worker?: string }): Promise<ReadRoute> {
  try {
    return await get<ReadRoute>(`/v1/cluster/route?${qs({ for: 'read', origin: o.repo, ...(o.lane ? { lane: o.lane } : {}), ...(o.worker ? { worker: o.worker } : {}) })}`)
  } catch (e) {
    throw asFilesError(e)
  }
}
