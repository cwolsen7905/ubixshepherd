// A worker's open decisions and requests, read through the controller. The Waiting on you
// list does not need this: the controller's GET /v1/waiting carries its workers' items, sent
// up the link, each naming its worker. What it lacks is a decision's options and why, and a
// request's message in full, so the side panel and a worker lane's page read them here while
// they are open. It is the one place that reads them: when the controller's list carries
// them in full, replace `workerWaiting` and keep this shape, and nothing that shows them
// changes.
import { asList } from '../api/client'
import type { DecisionView, RequestView, WaitingItem } from '../api/types'
import { cluster } from '../cluster/api'
import { readWorker, type Fresh } from './api'
import { polled, usePolled, type Polled } from './poll'
import { readable } from './work'

/** How often workers are asked while a view shows what waits on them. */
export const WAITING_POLL_MS = 15_000

/** Request states still open on a worker; a person can close any of them. */
export const OPEN_REQUESTS = 'needs_routing,pending,routed,reply_ready'

export interface WorkerDecision {
  worker: string
  decision: DecisionView
  fresh: Fresh
}

export interface WorkerRequest {
  worker: string
  request: RequestView
  fresh: Fresh
}

export interface WorkerWaiting {
  ready: boolean
  decisions: WorkerDecision[]
  requests: WorkerRequest[]
}

/** What the views read: a value, its changes, and a way to ask again after acting. */
export type WorkerWaitingSource = Polled<WorkerWaiting>

export const EMPTY_WAITING: WorkerWaiting = { ready: false, decisions: [], requests: [] }

export async function readWorkerWaiting(): Promise<WorkerWaiting> {
  let view
  try {
    view = await cluster.get()
  } catch {
    return { ...EMPTY_WAITING, ready: true }
  }
  if (view.role !== 'controller') return { ...EMPTY_WAITING, ready: true }
  const out: WorkerWaiting = { ready: true, decisions: [], requests: [] }
  await Promise.all(
    (view.workers ?? []).filter(readable).map(async (w) => {
      const [ds, rs] = await Promise.allSettled([
        readWorker<DecisionView[]>(w.name, 'decisions?state=open'),
        readWorker<RequestView[]>(w.name, `requests?state=${OPEN_REQUESTS}`),
      ])
      if (ds.status === 'fulfilled' && !ds.value.unsupported) {
        for (const d of asList<DecisionView>(ds.value.body)) if (d.state === 'open') out.decisions.push({ worker: w.name, decision: d, fresh: ds.value })
      }
      if (rs.status === 'fulfilled' && !rs.value.unsupported) {
        for (const r of asList<RequestView>(rs.value.body)) out.requests.push({ worker: w.name, request: r, fresh: rs.value })
      }
    }),
  )
  out.decisions.sort((a, b) => a.decision.created.localeCompare(b.decision.created))
  out.requests.sort((a, b) => a.request.created.localeCompare(b.request.created))
  return out
}

/** The source every view of a worker's waiting items reads. */
export const workerWaiting: WorkerWaitingSource = polled(readWorkerWaiting, EMPTY_WAITING, WAITING_POLL_MS)

export const useWorkerWaiting = (): WorkerWaiting => usePolled(workerWaiting)

/** The items of a Waiting on you list that are on a worker: their ids are that worker's. */
export function workerItems(items: readonly WaitingItem[]): WaitingItem[] {
  return items.filter((it) => Boolean(it.worker))
}

export function findDecision(w: WorkerWaiting, worker: string, id: number): WorkerDecision | undefined {
  return w.decisions.find((d) => d.worker === worker && d.decision.id === id)
}

export function findRequest(w: WorkerWaiting, worker: string, id: number): WorkerRequest | undefined {
  return w.requests.find((r) => r.worker === worker && r.request.id === id)
}
