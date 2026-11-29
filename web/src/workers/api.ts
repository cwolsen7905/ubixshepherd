// Reading and acting on a worker through the controller (docs/cluster.md): a read is the
// worker's own GET under /v1/cluster/workers/{name}/read/, an action its own POST under
// /act/, and /v1/cluster/route says which worker serves a repo. Every id in an answer is
// the worker's own, so callers keep the worker's name beside it.
import { ApiError, NetworkError, send } from '../api/client'

/** The controller waits 10 seconds for a worker; the browser waits a little longer for its answer. */
export const WORKER_TIMEOUT = 12_000

/** How fresh a read is: the worker's answer now, or the controller's last copy while it is offline. */
export interface Fresh {
  online: boolean
  stale: boolean
  /** When the worker gave the answer. */
  asOf?: string
  ageSeconds: number
  offlineSince?: string
  /** The worker's version serves no reads: not an error. */
  unsupported: boolean
  note?: string
}

/** The wire shape of a read or an action's answer (api.WorkerRead). */
interface WorkerReadWire {
  worker: string
  online: boolean
  status?: number
  body?: unknown
  as_of?: string
  stale?: boolean
  age_seconds?: number
  offline_since?: string
  unsupported?: boolean
  note?: string
  error?: string
}

export type Answered<T> = Fresh & { body: T | undefined }

/** What went wrong, in the kinds a person acts on differently. */
export type WorkerErrorKind =
  /** 503: the worker is offline, and the action was not sent or queued. */
  | 'offline'
  /** 501: the worker's version takes no actions through the link. */
  | 'unsupported'
  /** 409: the key was used for another action, or the lane's worker is offline or lost the repo. */
  | 'conflict'
  /** 504: the worker did not answer in time and may have done it: send it again with the same key. */
  | 'timeout'
  /** The browser could not reach the controller. */
  | 'network'
  | 'failed'

export class WorkerError extends Error {
  readonly status: number
  readonly kind: WorkerErrorKind
  readonly worker: string
  constructor(worker: string, status: number, kind: WorkerErrorKind, message: string) {
    super(message)
    this.worker = worker
    this.status = status
    this.kind = kind
  }
  /** Sending it again with the same key is safe and may be what finishes it. */
  get retryable(): boolean {
    return this.kind === 'timeout' || this.kind === 'offline' || this.kind === 'network'
  }
}

function kindOf(status: number): WorkerErrorKind {
  if (status === 503) return 'offline'
  if (status === 501) return 'unsupported'
  if (status === 409) return 'conflict'
  if (status === 504) return 'timeout'
  return 'failed'
}

/** The plain words for an error, from the controller's or the worker's own answer. */
function wordsOf(e: ApiError): string {
  const b = (e.body ?? {}) as WorkerReadWire
  return b.error || b.note || e.message
}

function toWorkerError(worker: string, e: unknown): WorkerError {
  if (e instanceof WorkerError) return e
  if (e instanceof ApiError) return new WorkerError(worker, e.status, kindOf(e.status), wordsOf(e))
  if (e instanceof NetworkError) return new WorkerError(worker, 0, 'network', e.message)
  return new WorkerError(worker, 0, 'failed', e instanceof Error ? e.message : String(e))
}

function fresh(w: WorkerReadWire): Fresh {
  return {
    online: Boolean(w.online),
    stale: Boolean(w.stale),
    ...(w.as_of ? { asOf: w.as_of } : {}),
    ageSeconds: w.age_seconds ?? 0,
    ...(w.offline_since ? { offlineSince: w.offline_since } : {}),
    unsupported: Boolean(w.unsupported),
    ...(w.note ? { note: w.note } : {}),
  }
}

const base = (worker: string) => `/v1/cluster/workers/${encodeURIComponent(worker)}`

/** A read of the worker's own `GET /v1/{path}`; `path` carries its query. Throws a WorkerError. */
export async function readWorker<T>(worker: string, path: string): Promise<Answered<T>> {
  try {
    const w = await send<WorkerReadWire>(`${base(worker)}/read/${path}`, { timeout: WORKER_TIMEOUT })
    return { ...fresh(w), body: w.body as T | undefined }
  } catch (e) {
    throw toWorkerError(worker, e)
  }
}

/**
 * The worker's own `POST /v1/{path}`, done as the person, named by `key`: the same key again
 * returns the first answer and does nothing twice. Throws a WorkerError.
 */
export async function actOnWorker<T>(worker: string, path: string, body: unknown, key: string): Promise<T> {
  try {
    const w = await send<WorkerReadWire>(`${base(worker)}/act/${path}`, {
      method: 'POST', body, headers: { 'Idempotency-Key': key }, timeout: WORKER_TIMEOUT,
    })
    return w.body as T
  } catch (e) {
    throw toWorkerError(worker, e)
  }
}

/** GET /v1/cluster/route: the worker that serves a repo for the caller, and why. */
export interface WorkerRoute {
  worker: string
  why: string
  others?: string[]
}

/**
 * Which worker serves the repo at `origin`. With `lane`, the worker the controller stored
 * that lane on (404 when none has it, 409 when several do or it is offline); with
 * `worker`, that lane's own worker must still serve it (409 otherwise).
 */
export async function routeWorker(origin: string, agent: string, worker = '', lane = ''): Promise<WorkerRoute> {
  const q = new URLSearchParams({ origin, ...(agent ? { agent } : {}), ...(worker ? { worker } : {}), ...(lane ? { lane } : {}) })
  try {
    return await send<WorkerRoute>(`/v1/cluster/route?${q}`, { timeout: WORKER_TIMEOUT })
  } catch (e) {
    throw toWorkerError(worker, e)
  }
}

/** A new idempotency key, made when a person first tries an action and kept for its retries. */
export function newKey(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()
  return `${Date.now().toString(16)}-${Math.random().toString(16).slice(2)}`
}

/**
 * A remote as the cluster compares it: host and path, lowercase, without a scheme, a user, a
 * port or `.git`, so the SSH and HTTPS forms of one repo are equal (workspace.NormalizeRemote).
 */
export function normalizeOrigin(remote: string): string {
  let s = remote.trim()
  if (!s) return ''
  const i = s.indexOf('://')
  if (i >= 0) {
    s = s.slice(i + 3)
    const at = s.lastIndexOf('@')
    if (at >= 0 && at < (s + '/').indexOf('/')) s = s.slice(at + 1)
    const slash = s.indexOf('/')
    if (slash >= 0) s = s.slice(0, slash).replace(/:.*$/, '') + s.slice(slash)
  } else {
    const at = s.indexOf('@')
    if (at >= 0) s = s.slice(at + 1).replace(':', '/') // scp-like user@host:path
  }
  return s.replace(/\/$/, '').replace(/\.git$/, '').toLowerCase()
}
